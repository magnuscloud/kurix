package report

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/go-pdf/fpdf"
)

// Markdown renders the document as GitHub-flavoured Markdown.
func (d *Doc) Markdown() []byte {
	var b bytes.Buffer
	prev := ""
	for _, bl := range d.Blocks {
		if prev == "bullet" && bl.Kind != "bullet" {
			b.WriteString("\n")
		}
		switch bl.Kind {
		case "heading":
			fmt.Fprintf(&b, "%s %s\n\n", strings.Repeat("#", min(bl.Level, 6)), mdInline(bl.Text))
		case "para":
			fmt.Fprintf(&b, "%s\n\n", mdInline(bl.Text))
		case "quote":
			fmt.Fprintf(&b, "> **%s**\n\n", mdInline(bl.Text))
		case "bullet":
			fmt.Fprintf(&b, "%s- %s\n", strings.Repeat("  ", bl.Level), mdInline(bl.Text))
		case "code":
			fence := "```"
			for _, l := range bl.Lines {
				if strings.Contains(l, "```") {
					fence = "~~~~"
				}
			}
			fmt.Fprintf(&b, "%s\n%s\n%s\n\n", fence, strings.Join(bl.Lines, "\n"), fence)
		case "table":
			b.WriteString("| " + strings.Join(mdCells(bl.Header), " | ") + " |\n")
			b.WriteString("|" + strings.Repeat(" --- |", len(bl.Header)) + "\n")
			for _, r := range bl.Rows {
				b.WriteString("| " + strings.Join(mdCells(r), " | ") + " |\n")
			}
			b.WriteString("\n")
		}
		prev = bl.Kind
	}
	return bytes.TrimRight(b.Bytes(), "\n")
}

var mdEscaper = strings.NewReplacer("<", "&lt;", ">", "&gt;")

func mdInline(s string) string { return mdEscaper.Replace(s) }

func mdCells(cells []string) []string {
	out := make([]string, len(cells))
	for i, c := range cells {
		c = strings.ReplaceAll(strings.ReplaceAll(c, "\n", " "), "|", `\|`)
		out[i] = mdInline(c)
	}
	return out
}

// pdfText maps characters the core PDF fonts (cp1252) lack.
var pdfText = strings.NewReplacer("→", "->", "×", "x", "•", "*", "…", "...", "—", "-", "–", "-", "·", "|", "≥", ">=", "≤", "<=", "✓", "v", "\t", "    ")

// PDF renders the document as an A4 PDF.
func (d *Doc) PDF() ([]byte, error) {
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetMargins(15, 15, 15)
	pdf.SetAutoPageBreak(true, 15)
	pdf.SetTitle(d.Title, true)
	pdf.SetCreator("Kurix", true)
	tr := pdf.UnicodeTranslatorFromDescriptor("")
	t := func(s string) string { return tr(pdfText.Replace(s)) }
	pdf.SetFooterFunc(func() {
		pdf.SetY(-10)
		pdf.SetFont("Helvetica", "", 7)
		pdf.SetTextColor(130, 130, 130)
		pdf.CellFormat(0, 4, t(fmt.Sprintf("Kurix · Intelligent Kubernetes Operations · page %d", pdf.PageNo())), "", 0, "C", false, 0, "")
	})
	pdf.AddPage()
	width, _ := pdf.GetPageSize()
	left, _, right, _ := pdf.GetMargins()
	usable := width - left - right

	for _, bl := range d.Blocks {
		pdf.SetTextColor(20, 24, 31)
		switch bl.Kind {
		case "heading":
			size := map[int]float64{1: 16, 2: 13, 3: 11.5, 4: 10.5, 5: 10}[min(bl.Level, 5)]
			if bl.Level <= 2 && pdf.GetY() > 200 {
				pdf.AddPage()
			}
			pdf.Ln(2)
			pdf.SetFont("Helvetica", "B", size)
			if bl.Level == 1 {
				pdf.SetTextColor(15, 118, 110)
			}
			pdf.MultiCell(0, size*0.5, t(bl.Text), "", "L", false)
			pdf.Ln(1)
		case "para":
			pdf.SetFont("Helvetica", "", 9)
			pdf.MultiCell(0, 4.4, t(bl.Text), "", "L", false)
			pdf.Ln(1.2)
		case "quote":
			r, g, b := toneColor(bl.Tone)
			pdf.SetFillColor(r, g, b)
			pdf.SetFont("Helvetica", "B", 9.5)
			pdf.MultiCell(0, 5, t(bl.Text), "", "L", true)
			pdf.Ln(1.5)
		case "bullet":
			pdf.SetFont("Helvetica", "", 8.8)
			indent := 3 + float64(bl.Level)*4
			pdf.SetX(left + indent)
			pdf.CellFormat(3, 4.2, t("•"), "", 0, "L", false, 0, "")
			pdf.MultiCell(usable-indent-3, 4.2, t(bl.Text), "", "L", false)
		case "code":
			pdf.SetFont("Courier", "", 7.6)
			pdf.SetFillColor(243, 244, 246)
			pdf.MultiCell(0, 3.7, t(strings.Join(bl.Lines, "\n")), "", "L", true)
			pdf.Ln(1.2)
		case "table":
			pdfTable(pdf, t, usable, bl)
			pdf.Ln(1.5)
		}
	}
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func toneColor(tone string) (int, int, int) {
	switch tone {
	case "critical":
		return 254, 226, 226
	case "warning":
		return 254, 243, 199
	case "healthy":
		return 220, 252, 231
	}
	return 229, 231, 235
}

// pdfTable draws a table with wrapped cells. Column widths follow the
// length of their content.
func pdfTable(pdf *fpdf.Fpdf, t func(string) string, usable float64, bl Block) {
	n := len(bl.Header)
	weights := make([]float64, n)
	for i, h := range bl.Header {
		weights[i] = float64(len(h)) + 4
	}
	for _, r := range bl.Rows {
		for i := 0; i < n && i < len(r); i++ {
			w := float64(len(r[i])) + 2 // room for padding, so short cells do not wrap
			if w > 60 {
				w = 60
			}
			if w > weights[i] {
				weights[i] = w
			}
		}
	}
	var total float64
	for _, w := range weights {
		total += w
	}
	widths := make([]float64, n)
	for i := range weights {
		widths[i] = usable * weights[i] / total
	}
	// Short cells (IDs, severities, counts) must not wrap: widen their
	// column to fit, taking the room from the widest column.
	pdf.SetFont("Helvetica", "B", 7.8)
	for i := 0; i < n; i++ {
		need := 0.0
		cells := []string{bl.Header[i]}
		for _, r := range bl.Rows {
			if i < len(r) {
				cells = append(cells, r[i])
			}
		}
		for _, c := range cells {
			if len(c) <= 16 {
				need = max(need, pdf.GetStringWidth(t(c))+6) // cell padding and fpdf margins
			}
		}
		if widths[i] < need {
			widest := 0
			for j := range widths {
				if widths[j] > widths[widest] {
					widest = j
				}
			}
			if widest != i && widths[widest]-(need-widths[i]) > 30 {
				widths[widest] -= need - widths[i]
				widths[i] = need
			}
		}
	}
	const lh = 3.8
	row := func(cells []string, header bool) {
		style := ""
		if header {
			style = "B"
		}
		pdf.SetFont("Helvetica", style, 7.8)
		lines := 1
		split := make([][]string, n)
		for i := 0; i < n; i++ {
			c := ""
			if i < len(cells) {
				c = t(cells[i])
			}
			split[i] = pdf.SplitText(c, widths[i]-2)
			if len(split[i]) == 0 {
				split[i] = []string{""}
			}
			lines = max(lines, len(split[i]))
		}
		h := float64(lines)*lh + 1.6
		_, pageH := pdf.GetPageSize()
		if pdf.GetY()+h > pageH-15 {
			pdf.AddPage()
		}
		x, y := pdf.GetX(), pdf.GetY()
		if header {
			pdf.SetFillColor(229, 231, 235)
			pdf.Rect(x, y, sum(widths), h, "F")
		}
		for i := 0; i < n; i++ {
			pdf.SetXY(x+sum(widths[:i])+1, y+0.8)
			pdf.MultiCell(widths[i]-2, lh, strings.Join(split[i], "\n"), "", "L", false)
		}
		pdf.SetDrawColor(209, 213, 219)
		pdf.Line(x, y+h, x+sum(widths), y+h)
		pdf.SetXY(x, y+h)
	}
	row(bl.Header, true)
	for _, r := range bl.Rows {
		row(r, false)
	}
}

func sum(l []float64) float64 {
	var s float64
	for _, x := range l {
		s += x
	}
	return s
}
