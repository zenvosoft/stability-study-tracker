package domain

import (
	"math"
	"testing"
	"time"
)

func near(t *testing.T, what string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// Values from printed tables of the t and F distributions.
func TestDistributions(t *testing.T) {
	near(t, "t(0.95; 10)", studentQuantile(0.95, 10), 1.812, 0.001)
	near(t, "t(0.975; 5)", studentQuantile(0.975, 5), 2.571, 0.001)
	near(t, "t(0.95; 1)", studentQuantile(0.95, 1), 6.314, 0.001)
	// F = 3.71 with 3 and 10 degrees of freedom has p = 0.05.
	near(t, "p of F", fTest(3.708*3, 3, 10, 10), 0.05, 0.0005)
}

func TestFitAndCrossing(t *testing.T) {
	// y = 100 - 0.5 x with residuals +1 -1 -1 +1, checked by hand:
	// slope -0.5, intercept 100, s = sqrt(4/2).
	points := []Point{{Month: 0, Value: 101}, {Month: 6, Value: 96}, {Month: 12, Value: 93}, {Month: 18, Value: 92}}
	l, ok := fit(points)
	if !ok {
		t.Fatal("no line")
	}
	near(t, "slope", l.Slope, -0.5, 1e-9)
	near(t, "intercept", l.Intercept, 100, 1e-9)
	near(t, "s", l.S, math.Sqrt2, 1e-9)
	limit := ProtocolTest{HasLow: true, Low: 85}
	x, found := l.crossing(limit)
	if !found {
		t.Fatal("no crossing")
	}
	near(t, "limit at crossing", l.Lower(x, limit), 85, 1e-6)
	if _, found := l.crossing(ProtocolTest{HasHigh: true, High: 200}); found {
		t.Error("a falling line must not cross a high limit")
	}
	if _, ok := fit(points[:2]); ok {
		t.Error("two points must not give a line")
	}
}

func TestPooling(t *testing.T) {
	batch := func(b int, start, slope float64) []Point {
		noise := []float64{0.1, -0.1, 0, -0.1, 0.1}
		var out []Point
		for i, m := range []float64{0, 3, 6, 9, 12} {
			out = append(out, Point{Batch: b, Month: m, Value: start + slope*m + noise[i]})
		}
		return out
	}
	join := func(a ...[]Point) (out []Point) {
		for _, x := range a {
			out = append(out, x...)
		}
		return out
	}
	for _, c := range []struct {
		want   string
		points []Point
	}{
		{ModelCommon, join(batch(0, 100, -0.2), batch(1, 100, -0.2))},
		{ModelParallel, join(batch(0, 100, -0.2), batch(1, 98, -0.2))},
		{ModelSeparate, join(batch(0, 100, -0.2), batch(1, 100, -0.6))},
	} {
		p, ok := pool(c.points, 2, 0.25)
		if !ok || p.Model != c.want {
			t.Errorf("model = %q, want %q", p.Model, c.want)
		}
	}
}

func TestUnusual(t *testing.T) {
	earlier := []Point{{Month: 0, Value: 100}, {Month: 3, Value: 99.4}, {Month: 6, Value: 99.1}, {Month: 9, Value: 98.4}}
	if _, _, odd := unusual(earlier, 12, 98, 1, 95); odd {
		t.Error("98.0 follows the trend")
	}
	if _, _, odd := unusual(earlier, 12, 95, 1, 95); !odd {
		t.Error("95.0 does not follow the trend")
	}
}

func TestKinetic(t *testing.T) {
	near(t, "constant", kinetic(3*kineticTerm(25), 3), 25, 1e-6)
	if k := kinetic(kineticTerm(20)+kineticTerm(30), 2); k <= 25 || k >= 27 {
		t.Errorf("kinetic mean of 20 and 30 = %v, must be a little above 25", k)
	}
}

func TestMonthsAndRounding(t *testing.T) {
	d := addMonths(time.Date(2026, 1, 31, 0, 0, 0, 0, time.Local), 1)
	if d.Month() != time.February || d.Day() != 28 {
		t.Errorf("31 January + 1 month = %v", d)
	}
	near(t, "1.005", roundTo(1.005, 2), 1.01, 1e-12)
	near(t, "-1.25", roundTo(-1.25, 1), -1.3, 1e-12)
}
