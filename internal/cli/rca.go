package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/magnuscloud/kurix/internal/assess"
	"github.com/magnuscloud/kurix/internal/finops"
	"github.com/magnuscloud/kurix/internal/rca"
	"github.com/magnuscloud/kurix/internal/report"
)

func newRCACommand(g *globalOptions) *cobra.Command {
	var ns, kind string
	cmd := &cobra.Command{
		Use:     "rca <namespace>/<workload> | <namespace>/<kind>/<name>",
		Aliases: []string{"diagnose", "why"},
		Short:   "Find the probable root cause of a failing workload, with the evidence",
		Long: `Diagnose a workload: Kurix collects its logs (current and previous run),
events, status, rollout history with a diff of the latest change, and
related objects (Services, ConfigMaps, Secrets' key names, volume claims,
nodes), then matches deterministic rules against that evidence.

Every cause cites the log lines, events or diff entries it rests on. When no
rule matches, the verdict is "unknown": Kurix does not guess. Fixes are
suggestions only; nothing is changed.

Examples:
  kurix rca application-dev/payment-service
  kurix rca application-dev/deployment/payment-service
  kurix rca -n analytics job/ledger-reconcile-29071440
  kurix rca application-dev/payment-service -o md > rca.md`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if g.output != "table" && g.output != "json" && g.output != "md" && g.output != "markdown" {
				return fmt.Errorf("unsupported output %q (use table, json or md)", g.output)
			}
			t, err := rca.ParseTarget(args[0], ns)
			if err != nil {
				return err
			}
			if kind != "" {
				if t.Kind = rca.NormalizeKind(kind); t.Kind == "" {
					return fmt.Errorf("unknown kind %q", kind)
				}
			}
			in, err := g.inspector()
			defer g.closeConn()
			if err != nil {
				return err
			}
			ctx, cancel := g.ctx(cmd.Context())
			defer cancel()
			r, err := rca.Engine{Inspector: in}.Diagnose(ctx, t)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			switch g.output {
			case "json":
				return newPrinter(out).json(r)
			case "md", "markdown":
				_, err := out.Write(append(report.RCADoc(r).Markdown(), '\n'))
				return err
			}
			printRCA(out, r)
			return nil
		},
	}
	cmd.Flags().StringVarP(&ns, "namespace", "n", "", "namespace, when the argument has none (default \"default\")")
	cmd.Flags().StringVar(&kind, "kind", "", "workload kind: deployment, statefulset, daemonset, job, cronjob or pod (default: try each)")
	return cmd
}

func newReportCommand(g *globalOptions) *cobra.Command {
	var format, file, scope, area string
	var max int
	var noAssess, system bool
	cmd := &cobra.Command{
		Use:   "report [<namespace>/<workload>]",
		Short: "Export a health, root-cause and assessment report as Markdown or PDF",
		Long: `Write a report of the cluster's health, its findings, the root-cause
analysis of each failing workload and the networking, security and
configuration assessment; or of one workload when given; or of the
assessment alone with --scope assessment.

Examples:
  kurix report --format pdf --out kurix-report.pdf
  kurix report application-dev/payment-service --format md
  kurix report --scope assessment --area security --format pdf --out security.pdf`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			format = strings.ToLower(format)
			if format == "markdown" {
				format = "md"
			}
			if format != "md" && format != "pdf" {
				return fmt.Errorf("unsupported format %q (use md or pdf)", format)
			}
			if format == "pdf" && file == "" {
				return fmt.Errorf("a PDF needs --out <file>")
			}
			in, err := g.inspector()
			defer g.closeConn()
			if err != nil {
				return err
			}
			ctx, cancel := g.ctx(cmd.Context())
			defer cancel()
			eng := rca.Engine{Inspector: in}
			var doc *report.Doc
			if scope == "assessment" {
				o, err := assessFlags(area, system)
				if err != nil {
					return err
				}
				a, err := assess.Run(ctx, in, o)
				if err != nil {
					return err
				}
				doc = report.AssessmentDoc(a)
			} else if scope == "finops" {
				f, err := finops.Run(ctx, in, finopsOptions(in))
				if err != nil {
					return err
				}
				doc = report.FinOpsDoc(f)
			} else if scope != "" && scope != "health" {
				return fmt.Errorf("unsupported scope %q (use health, assessment or finops)", scope)
			} else if len(args) == 1 {
				t, err := rca.ParseTarget(args[0], "")
				if err != nil {
					return err
				}
				r, err := eng.Diagnose(ctx, t)
				if err != nil {
					return err
				}
				doc = report.RCADoc(r)
			} else {
				h, err := in.Health(ctx)
				if err != nil {
					return err
				}
				var a *assess.Report
				if !noAssess {
					if a, err = assess.Run(ctx, in, assess.Options{}); err != nil {
						return err
					}
				}
				doc = report.HealthDoc(h, eng.DiagnoseAll(ctx, h, max), a)
			}
			var body []byte
			if format == "pdf" {
				if body, err = doc.PDF(); err != nil {
					return err
				}
			} else {
				body = append(doc.Markdown(), '\n')
			}
			if file == "" || file == "-" {
				_, err = cmd.OutOrStdout().Write(body)
				return err
			}
			if err := os.WriteFile(file, body, 0o644); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Wrote %s (%d KB)\n", file, (len(body)+1023)/1024)
			return nil
		},
	}
	cmd.Flags().StringVar(&format, "format", "md", "md or pdf")
	cmd.Flags().StringVar(&file, "out", "", "file to write (default: standard output; required for pdf)")
	cmd.Flags().IntVar(&max, "max", 15, "most workloads to diagnose")
	cmd.Flags().StringVar(&scope, "scope", "health", "health (health, root cause and assessment), assessment or finops")
	cmd.Flags().StringVar(&area, "area", "", "with --scope assessment: network, security or config (default all)")
	cmd.Flags().BoolVar(&system, "include-system", false, "with --scope assessment: also assess kube-* and *-system namespaces")
	cmd.Flags().BoolVar(&noAssess, "no-assessment", false, "leave the assessment out of the health report")
	return cmd
}

func printRCA(w io.Writer, r *rca.Report) {
	t := r.Target
	fmt.Fprintf(w, "%s %s/%s: %s\n", t.Kind, t.Namespace, t.Name, r.Status)
	for _, s := range r.Symptoms {
		fmt.Fprintf(w, "  symptom: %s\n", s)
	}
	fmt.Fprintf(w, "\n%s\n", r.Summary)
	for i, c := range r.Causes {
		fmt.Fprintf(w, "\n%d. %s\n   confidence %s · %s · rule %s\n   %s\n", i+1, c.Title, c.Confidence, c.Category, c.ID, c.Explanation)
		if len(c.Citations) > 0 {
			fmt.Fprintln(w, "   evidence:")
			for _, cit := range c.Citations {
				fmt.Fprintf(w, "     [%s] %s\n       %s\n", cit.Source, cit.Ref, truncate(cit.Text, 220))
			}
		}
		if len(c.Fixes) > 0 {
			fmt.Fprintln(w, "   suggested fixes (not applied):")
			for _, f := range c.Fixes {
				fmt.Fprintf(w, "     - %s\n", f.Title)
				if f.Command != "" {
					fmt.Fprintf(w, "         $ %s\n", f.Command)
				}
			}
		}
	}
	if r.Verdict == rca.VerdictUnknown {
		printed := 0
		for _, pe := range r.Evidence.Pods {
			for _, l := range pe.Logs {
				for _, e := range l.ErrorLines {
					if printed == 0 {
						fmt.Fprintln(w, "\nError lines Kurix found (unexplained):")
					}
					if printed < 8 {
						fmt.Fprintf(w, "  %s/%s:%d  %s\n", pe.Pod.Name, l.Container, e.N, truncate(e.Text, 200))
					}
					printed++
				}
			}
		}
		warnings := 0
		for _, e := range r.Evidence.Events {
			if e.Type == "Warning" && warnings < 5 {
				if warnings == 0 {
					fmt.Fprintln(w, "\nWarning events:")
				}
				fmt.Fprintf(w, "  %s %s: %s\n", e.Reason, e.Object, truncate(e.Message, 200))
				warnings++
			}
		}
	}
	if ro := r.Evidence.Rollout; ro != nil && ro.Previous != nil && len(ro.Changes) > 0 {
		fmt.Fprintf(w, "\nRollout: revision %d -> %d changed:\n", ro.Previous.Number, ro.Current.Number)
		for _, c := range ro.Changes {
			what := c.Field
			if c.Key != "" {
				what += " " + c.Key
			}
			fmt.Fprintf(w, "  %s: %s -> %s\n", what, dash(c.From), dash(c.To))
		}
	}
	for _, n := range r.Notes {
		fmt.Fprintf(w, "\nnote: %s\n", n)
	}
	if len(r.Checked) > 0 {
		fmt.Fprintf(w, "\nChecked %d rules. Kurix is read-only; nothing was changed.\n", len(r.Checked))
	}
}
