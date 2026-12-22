package handlers

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"strconv"
	"strings"

	"zenvosoft.com/stability-study-tracker/internal/domain"
	"zenvosoft.com/stability-study-tracker/internal/platform/web"
)

var colors = []string{"#0e7490", "#b45309", "#6d28d9", "#15803d", "#be185d", "#475569"}

// curve is one batch in a chart.
type curve struct {
	Name    string
	Color   string
	Points  []domain.Point
	Line    domain.Line
	HasLine bool
}

// chart draws points, fitted lines, confidence limits and acceptance limits.
func chart(curves []curve, t domain.ProtocolTest, unit string, end float64) template.HTML {
	const w, h, left, right, top, bottom = 760.0, 340.0, 62.0, 16.0, 14.0, 44.0
	for _, c := range curves {
		for _, p := range c.Points {
			end = max(end, p.Month)
		}
	}
	end = min(max(end, 3), domain.MaxMonths)
	lo, hi := math.Inf(1), math.Inf(-1)
	see := func(v float64) { lo, hi = min(lo, v), max(hi, v) }
	if t.HasLow {
		see(t.Low)
	}
	if t.HasHigh {
		see(t.High)
	}
	for _, c := range curves {
		for _, p := range c.Points {
			see(p.Value)
		}
		if c.HasLine {
			see(c.Line.At(end))
		}
	}
	if math.IsInf(lo, 0) {
		return ""
	}
	pad := max((hi-lo)*0.12, math.Abs(hi)*0.001, 1e-6)
	lo, hi = lo-pad, hi+pad
	x := func(m float64) float64 { return left + m/end*(w-left-right) }
	y := func(v float64) float64 { return top + (hi-min(max(v, lo), hi))/(hi-lo)*(h-top-bottom) }

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="chart" viewBox="0 0 %g %g" role="img" aria-label="Results over time with trend and limits">`, w, h)
	step := niceStep((hi - lo) / 5)
	digits := max(0, int(math.Ceil(-math.Log10(step)-1e-9)))
	for v := math.Ceil(lo/step) * step; v <= hi; v += step {
		if math.Abs(v) < step/1e6 {
			v = 0 // no "-0"
		}
		fmt.Fprintf(&b, `<line x1="%g" x2="%g" y1="%.1f" y2="%.1f" stroke="#e2e8f0"/><text x="%g" y="%.1f" text-anchor="end">%s</text>`, left, w-right, y(v), y(v), left-8, y(v)+4, strconv.FormatFloat(v, 'f', digits, 64))
	}
	months := 3.0
	for _, m := range []float64{3, 6, 12} {
		if months = m; end/m <= 14 {
			break
		}
	}
	for m := 0.0; m <= end; m += months {
		fmt.Fprintf(&b, `<line x1="%.1f" x2="%.1f" y1="%g" y2="%g" stroke="#94a3b8"/><text x="%.1f" y="%g" text-anchor="middle">%g</text>`, x(m), x(m), h-bottom, h-bottom+5, x(m), h-bottom+19, m)
	}
	fmt.Fprintf(&b, `<line x1="%g" x2="%g" y1="%g" y2="%g" stroke="#94a3b8"/><text x="%g" y="%g" text-anchor="middle">Months</text>`, left, w-right, h-bottom, h-bottom, (left+w-right)/2, h-6)
	limit := func(v float64, name string) {
		dy := -5.0
		if name == "Upper limit" {
			dy = 15
		}
		fmt.Fprintf(&b, `<line x1="%g" x2="%g" y1="%.1f" y2="%.1f" stroke="#b91c1c" stroke-width="2"/><text class="limit" x="%g" y="%.1f">%s %s</text>`, left, w-right, y(v), y(v), left+8, y(v)+dy, name, html.EscapeString(web.FormatFloat(v)+" "+unit))
	}
	if t.HasLow {
		limit(t.Low, "Lower limit")
	}
	if t.HasHigh {
		limit(t.High, "Upper limit")
	}
	path := func(f func(m float64) float64) string {
		var p strings.Builder
		pen, was := "M", false
		for i := 0; i <= 60; i++ {
			m := end * float64(i) / 60
			v := f(m)
			if v < lo || v > hi { // leaves the picture
				pen, was = "M", false
				continue
			}
			if was {
				pen = "L"
			}
			fmt.Fprintf(&p, "%s%.1f %.1f", pen, x(m), y(v))
			was = true
		}
		return p.String()
	}
	for _, c := range curves {
		if c.HasLine {
			fmt.Fprintf(&b, `<path d="%s" fill="none" stroke="%s" stroke-width="2"/>`, path(c.Line.At), c.Color)
			if t.HasLow {
				fmt.Fprintf(&b, `<path d="%s" fill="none" stroke="%s" stroke-width="1.5" stroke-dasharray="6 4"/>`, path(func(m float64) float64 { return c.Line.Lower(m, t) }), c.Color)
			}
			if t.HasHigh {
				fmt.Fprintf(&b, `<path d="%s" fill="none" stroke="%s" stroke-width="1.5" stroke-dasharray="6 4"/>`, path(func(m float64) float64 { return c.Line.Upper(m, t) }), c.Color)
			}
		}
		for _, p := range c.Points {
			fill := c.Color
			if p.Below {
				fill = "#fff"
			}
			fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="4.5" fill="%s" stroke="%s" stroke-width="2"><title>%s, month %g: %s</title></circle>`, x(p.Month), y(p.Value), fill, c.Color, html.EscapeString(c.Name), p.Month, web.FormatFloat(p.Value))
		}
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func niceStep(v float64) float64 {
	base := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 2, 5} {
		if v <= m*base {
			return m * base
		}
	}
	return 10 * base
}

func ids(c *web.Ctx, names ...string) ([]int64, error) {
	f := web.NewForm(nil)
	out := make([]int64, len(names))
	for i, n := range names {
		f.Values.Set(n, c.Query(n))
		out[i] = f.ID(n, strings.ToUpper(n[:1])+n[1:], true)
	}
	if !f.OK() {
		return nil, formFault(f)
	}
	return out, nil
}

func (h *handler) trend(c *web.Ctx) error {
	id, err := ids(c, "study", "condition", "test")
	if err != nil {
		return err
	}
	v, err := h.svc.Trend(id[0], id[1], id[2])
	if err != nil {
		return err
	}
	end := float64(v.Product.ClaimMonths)
	if v.Crosses {
		end = max(end, math.Ceil(v.Crossing)+3)
	}
	return c.Render("trend", "Trend: "+v.Test.Test.Name, struct {
		domain.Trend
		Chart template.HTML
	}{v, chart([]curve{{"Batch " + v.Study.Batch, colors[0], v.Points, v.Line, v.HasLine}}, v.Test.Line, v.Test.Test.Unit, end)})
}

func (h *handler) analysisList(c *web.Ctx) error {
	rows, err := h.svc.Choices()
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, rows, 50)
	return c.Render("analyses", "Shelf life", struct {
		Rows  []domain.Choice
		Pager web.Pager
	}{items, pager})
}

type batchLine struct {
	domain.Batch
	Color string
}

func (h *handler) analysis(c *web.Ctx) error {
	id, err := ids(c, "product", "condition", "test")
	if err != nil {
		return err
	}
	v, err := h.svc.Analyse(id[0], id[1], id[2])
	if err != nil {
		return err
	}
	d := struct {
		domain.Analysis
		Lines []batchLine
		Chart template.HTML
	}{Analysis: v}
	var curves []curve
	for i, b := range v.Batches {
		color := colors[i%len(colors)]
		d.Lines = append(d.Lines, batchLine{b, color})
		curves = append(curves, curve{"Batch " + b.Study.Batch, color, b.Points, b.Line, v.Ok})
	}
	if v.Ok {
		end := max(float64(v.Choice.Product.ClaimMonths), v.Cap)
		if v.Crosses {
			end = max(end, math.Ceil(v.Crossing)+3)
		}
		d.Chart = chart(curves, v.Limits, v.Choice.Test.Unit, end)
	}
	return c.Render("analysis", "Shelf life of "+v.Choice.Product.Name, d)
}
