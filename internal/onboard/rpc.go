package onboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/smithy-go"
)

// The EC2 and SSM SDK packages add about 40 MB to the binary for the three
// read-only calls Kurix makes, so those calls are made here directly:
// SigV4-signed HTTPS requests with the same credentials and proxy settings.

// Instance is the part of an EC2 instance discovery needs.
type Instance struct {
	ID, State, PrivateIP, VpcID string
	Tags                        map[string]string
	Launched                    time.Time
}

// EC2API lists regions and instances (read-only).
type EC2API interface {
	DescribeRegions(ctx context.Context) ([]string, error)
	DescribeInstances(ctx context.Context) ([]Instance, error)
}

// SSMAPI reports SSM agent ping status per instance ID (read-only).
type SSMAPI interface {
	PingStatuses(ctx context.Context) (map[string]string, error)
}

// STSAPI says who a set of credentials belongs to (read-only).
type STSAPI interface {
	GetCallerIdentity(ctx context.Context) (Identity, error)
}

// apiError is an AWS error response. It implements smithy.APIError so
// errText and errCode treat it like the SDK's errors.
type apiError struct {
	Code, Message string
	Status        int
}

func (e *apiError) Error() string                 { return e.Code + ": " + e.Message }
func (e *apiError) ErrorCode() string             { return e.Code }
func (e *apiError) ErrorMessage() string          { return e.Message }
func (e *apiError) ErrorFault() smithy.ErrorFault { return smithy.FaultUnknown }

func endpoint(service, region string) string {
	return "https://" + service + "." + region + "." + dnsSuffix(region) + "/"
}

func dnsSuffix(region string) string {
	if strings.HasPrefix(region, "cn-") {
		return "amazonaws.com.cn"
	}
	return "amazonaws.com"
}

// rpc signs and sends one request.
type rpc struct {
	cfg     aws.Config
	service string
	client  *http.Client
	url     string // endpoint override, for tests
}

func newRPC(cfg aws.Config, service string) rpc {
	c := &http.Client{Timeout: 60 * time.Second}
	if hc, ok := cfg.HTTPClient.(*http.Client); ok && hc != nil {
		c = hc
	}
	return rpc{cfg: cfg, service: service, client: c}
}

func (r rpc) send(ctx context.Context, body []byte, header http.Header) ([]byte, error) {
	u := r.url
	if u == "" {
		u = endpoint(r.service, r.cfg.Region)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	creds, err := r.cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, hex.EncodeToString(sum[:]), r.service, r.cfg.Region, time.Now().UTC()); err != nil {
		return nil, err
	}
	var res *http.Response
	for attempt := 0; ; attempt++ {
		req.Body = io.NopCloser(bytes.NewReader(body))
		res, err = r.client.Do(req)
		// Retry throttling and server errors a few times, like the SDK.
		if err == nil && res.StatusCode != http.StatusTooManyRequests && res.StatusCode < 500 || attempt == 3 {
			break
		}
		if err == nil {
			res.Body.Close()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(300*(1<<attempt)) * time.Millisecond):
		}
	}
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		return nil, r.decodeError(res.StatusCode, b)
	}
	return b, nil
}

func (r rpc) decodeError(status int, b []byte) error {
	e := &apiError{Status: status, Code: http.StatusText(status)}
	var q struct {
		Errors []struct {
			Code    string `xml:"Code"`
			Message string `xml:"Message"`
		} `xml:"Errors>Error"`
	}
	var sq struct { // STS: <ErrorResponse><Error>...
		Code    string `xml:"Error>Code"`
		Message string `xml:"Error>Message"`
	}
	var j struct {
		Type    string `json:"__type"`
		Message string `json:"message"`
		Msg     string `json:"Message"`
	}
	switch {
	case xml.Unmarshal(b, &q) == nil && len(q.Errors) > 0:
		e.Code, e.Message = q.Errors[0].Code, q.Errors[0].Message
	case xml.Unmarshal(b, &sq) == nil && sq.Code != "":
		e.Code, e.Message = sq.Code, sq.Message
	case json.Unmarshal(b, &j) == nil && j.Type != "":
		e.Code = j.Type[strings.LastIndex(j.Type, "#")+1:]
		e.Message = j.Message + j.Msg
	}
	return e
}

// ---- EC2 (Query protocol, XML responses) -----------------------------------

type ec2Client struct{ rpc }

const ec2Version = "2016-11-15"

func (c ec2Client) call(ctx context.Context, action string, params url.Values, out any) error {
	params.Set("Action", action)
	params.Set("Version", ec2Version)
	b, err := c.send(ctx, []byte(params.Encode()), http.Header{"Content-Type": {"application/x-www-form-urlencoded; charset=utf-8"}})
	if err != nil {
		return err
	}
	return xml.Unmarshal(b, out)
}

func (c ec2Client) DescribeRegions(ctx context.Context) ([]string, error) {
	var out struct {
		Regions []string `xml:"regionInfo>item>regionName"`
	}
	if err := c.call(ctx, "DescribeRegions", url.Values{}, &out); err != nil {
		return nil, err
	}
	return out.Regions, nil
}

type xmlInstance struct {
	ID        string `xml:"instanceId"`
	State     string `xml:"instanceState>name"`
	PrivateIP string `xml:"privateIpAddress"`
	VpcID     string `xml:"vpcId"`
	Launch    string `xml:"launchTime"`
	Tags      []struct {
		Key   string `xml:"key"`
		Value string `xml:"value"`
	} `xml:"tagSet>item"`
}

func (c ec2Client) DescribeInstances(ctx context.Context) ([]Instance, error) {
	var all []Instance
	next := ""
	for {
		p := url.Values{}
		p.Set("Filter.1.Name", "instance-state-name")
		for i, s := range []string{"pending", "running", "stopping", "stopped"} {
			p.Set("Filter.1.Value."+strconv.Itoa(i+1), s)
		}
		p.Set("MaxResults", "1000")
		if next != "" {
			p.Set("NextToken", next)
		}
		var out struct {
			Reservations []struct {
				Instances []xmlInstance `xml:"instancesSet>item"`
			} `xml:"reservationSet>item"`
			NextToken string `xml:"nextToken"`
		}
		if err := c.call(ctx, "DescribeInstances", p, &out); err != nil {
			return nil, err
		}
		for _, r := range out.Reservations {
			for _, x := range r.Instances {
				in := Instance{ID: x.ID, State: x.State, PrivateIP: x.PrivateIP, VpcID: x.VpcID, Tags: map[string]string{}}
				in.Launched, _ = time.Parse(time.RFC3339, x.Launch)
				for _, t := range x.Tags {
					in.Tags[t.Key] = t.Value
				}
				all = append(all, in)
			}
		}
		if next = out.NextToken; next == "" {
			return all, nil
		}
	}
}

// ---- SSM (JSON 1.1 protocol) -----------------------------------------------

type ssmClient struct{ rpc }

func (c ssmClient) PingStatuses(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	next := ""
	for {
		in := map[string]any{"MaxResults": 50}
		if next != "" {
			in["NextToken"] = next
		}
		body, _ := json.Marshal(in)
		b, err := c.send(ctx, body, http.Header{
			"Content-Type": {"application/x-amz-json-1.1"},
			"X-Amz-Target": {"AmazonSSM.DescribeInstanceInformation"},
		})
		if err != nil {
			return nil, err
		}
		var res struct {
			List []struct {
				InstanceID string `json:"InstanceId"`
				PingStatus string `json:"PingStatus"`
			} `json:"InstanceInformationList"`
			NextToken string `json:"NextToken"`
		}
		if err := json.Unmarshal(b, &res); err != nil {
			return nil, fmt.Errorf("reading the SSM response: %w", err)
		}
		for _, i := range res.List {
			out[i.InstanceID] = i.PingStatus
		}
		if next = res.NextToken; next == "" {
			return out, nil
		}
	}
}

// ---- STS (Query protocol, XML responses) -----------------------------------

type stsClient struct{ rpc }

func (c stsClient) GetCallerIdentity(ctx context.Context) (Identity, error) {
	p := url.Values{"Action": {"GetCallerIdentity"}, "Version": {"2011-06-15"}}
	b, err := c.send(ctx, []byte(p.Encode()), http.Header{"Content-Type": {"application/x-www-form-urlencoded; charset=utf-8"}})
	if err != nil {
		return Identity{}, err
	}
	var out struct {
		Account string `xml:"GetCallerIdentityResult>Account"`
		Arn     string `xml:"GetCallerIdentityResult>Arn"`
		UserID  string `xml:"GetCallerIdentityResult>UserId"`
	}
	if err := xml.Unmarshal(b, &out); err != nil {
		return Identity{}, fmt.Errorf("reading the STS response: %w", err)
	}
	return Identity{Account: out.Account, Arn: out.Arn, UserID: out.UserID}, nil
}

// TerminateSession ends an SSM session (used when Kurix closes a tunnel).
func (c ssmClient) TerminateSession(ctx context.Context, id string) error {
	body, _ := json.Marshal(map[string]string{"SessionId": id})
	_, err := c.send(ctx, body, http.Header{
		"Content-Type": {"application/x-amz-json-1.1"},
		"X-Amz-Target": {"AmazonSSM.TerminateSession"},
	})
	return err
}
