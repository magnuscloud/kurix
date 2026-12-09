package onboard

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
)

func testRPC(t *testing.T, service string, h http.HandlerFunc) rpc {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	cfg := aws.Config{Region: "eu-west-1", Credentials: credentials.NewStaticCredentialsProvider("AKID", "SECRET", "TOKEN")}
	return rpc{cfg: cfg, service: service, client: srv.Client(), url: srv.URL}
}

const instancesPage1 = `<DescribeInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/">
 <reservationSet><item><instancesSet>
  <item><instanceId>i-0aaaaaaaaaaaaaaa1</instanceId><instanceState><code>16</code><name>running</name></instanceState>
   <privateIpAddress>10.0.1.5</privateIpAddress><vpcId>vpc-a</vpcId>
   <tagSet><item><key>Name</key><value>prod-bastion</value></item><item><key>env</key><value>prod</value></item></tagSet></item>
 </instancesSet></item></reservationSet>
 <nextToken>page2</nextToken>
</DescribeInstancesResponse>`

const instancesPage2 = `<DescribeInstancesResponse><reservationSet><item><instancesSet>
  <item><instanceId>i-0bbbbbbbbbbbbbbb2</instanceId><instanceState><name>stopped</name></instanceState><vpcId>vpc-b</vpcId></item>
 </instancesSet></item></reservationSet></DescribeInstancesResponse>`

func TestEC2QueryClient(t *testing.T) {
	var forms []string
	c := ec2Client{testRPC(t, "ec2", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AKID/") || r.Header.Get("X-Amz-Security-Token") != "TOKEN" {
			t.Errorf("request not signed: %v", r.Header)
		}
		b, _ := io.ReadAll(r.Body)
		forms = append(forms, string(b))
		switch {
		case strings.Contains(string(b), "Action=DescribeRegions"):
			_, _ = io.WriteString(w, `<DescribeRegionsResponse><regionInfo><item><regionName>eu-west-1</regionName></item><item><regionName>us-east-1</regionName></item></regionInfo></DescribeRegionsResponse>`)
		case strings.Contains(string(b), "NextToken=page2"):
			_, _ = io.WriteString(w, instancesPage2)
		default:
			_, _ = io.WriteString(w, instancesPage1)
		}
	})}
	regions, err := c.DescribeRegions(context.Background())
	if err != nil || strings.Join(regions, ",") != "eu-west-1,us-east-1" {
		t.Fatalf("regions = %v, %v", regions, err)
	}
	ins, err := c.DescribeInstances(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ins) != 2 || ins[0].ID != "i-0aaaaaaaaaaaaaaa1" || ins[0].State != "running" || ins[0].Tags["Name"] != "prod-bastion" || ins[0].VpcID != "vpc-a" || ins[1].State != "stopped" {
		t.Fatalf("instances = %+v", ins)
	}
	if !strings.Contains(forms[1], "Filter.1.Name=instance-state-name") || !strings.Contains(forms[1], "Version=2016-11-15") {
		t.Errorf("form = %s", forms[1])
	}
}

func TestRPCErrors(t *testing.T) {
	c := ec2Client{testRPC(t, "ec2", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<Response><Errors><Error><Code>UnauthorizedOperation</Code><Message>You are not authorized</Message></Error></Errors></Response>`)
	})}
	_, err := c.DescribeRegions(context.Background())
	if errCode(err) != "UnauthorizedOperation" || errText(err) != "UnauthorizedOperation: You are not authorized" {
		t.Fatalf("err = %v (%s)", err, errCode(err))
	}
	s := ssmClient{testRPC(t, "ssm", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"__type":"com.amazonaws.ssm#AccessDeniedException","message":"no ssm"}`)
	})}
	_, err = s.PingStatuses(context.Background())
	if errCode(err) != "AccessDeniedException" {
		t.Fatalf("err = %v", err)
	}
}

func TestSSMJSONClient(t *testing.T) {
	s := ssmClient{testRPC(t, "ssm", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Amz-Target") != "AmazonSSM.DescribeInstanceInformation" {
			t.Errorf("target = %s", r.Header.Get("X-Amz-Target"))
		}
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), `"NextToken":"n2"`) {
			_, _ = io.WriteString(w, `{"InstanceInformationList":[{"InstanceId":"i-2","PingStatus":"ConnectionLost"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"InstanceInformationList":[{"InstanceId":"i-1","PingStatus":"Online"}],"NextToken":"n2"}`)
	})}
	got, err := s.PingStatuses(context.Background())
	if err != nil || got["i-1"] != "Online" || got["i-2"] != "ConnectionLost" {
		t.Fatalf("ping = %v, %v", got, err)
	}
}

func TestSSMTerminateSessionAndSTSIdentity(t *testing.T) {
	var target, body string
	c := ssmClient{testRPC(t, "ssm", func(w http.ResponseWriter, r *http.Request) {
		target = r.Header.Get("X-Amz-Target")
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		_, _ = io.WriteString(w, `{"SessionId":"root-abc"}`)
	})}
	if err := c.TerminateSession(context.Background(), "root-abc"); err != nil {
		t.Fatal(err)
	}
	if target != "AmazonSSM.TerminateSession" || body != `{"SessionId":"root-abc"}` {
		t.Errorf("target %q body %q", target, body)
	}

	s := stsClient{testRPC(t, "sts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<GetCallerIdentityResponse><GetCallerIdentityResult><Arn>arn:aws:iam::123:root</Arn><UserId>123</UserId><Account>123</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
	})}
	id, err := s.GetCallerIdentity(context.Background())
	if err != nil || id.Account != "123" || id.Arn != "arn:aws:iam::123:root" {
		t.Fatalf("%+v %v", id, err)
	}
	bad := stsClient{testRPC(t, "sts", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = io.WriteString(w, `<ErrorResponse><Error><Type>Sender</Type><Code>ExpiredToken</Code><Message>The security token included in the request is expired</Message></Error></ErrorResponse>`)
	})}
	if _, err := bad.GetCallerIdentity(context.Background()); errCode(err) != "ExpiredToken" {
		t.Errorf("error code = %q (%v)", errCode(err), err)
	}
}
