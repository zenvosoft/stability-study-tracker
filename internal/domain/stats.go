package domain

import (
	"math"
	"sort"
)

// Point is one numeric result at a time point.
type Point struct {
	Batch int // index of the batch
	Month float64
	Value float64
	Below bool // reported as "less than"; not used for the line
}

// Line is a fitted trend with what is needed for its confidence limits.
type Line struct {
	N         int
	Intercept float64
	Slope     float64
	S         float64 // residual standard deviation
	DF        int     // degrees of freedom of S
	Weight    float64 // 1/n of the points that fix the level
	Center    float64 // mean month of these points
	Sxx       float64 // sum of squares of the months that fix the slope
}

// At is the value of the line at a month.
func (l Line) At(x float64) float64 { return l.Intercept + l.Slope*x }

// half is the half width of the confidence interval of the mean at x.
func (l Line) half(x, chance float64) float64 {
	if l.DF < 1 || l.Sxx <= 0 {
		return 0
	}
	return studentQuantile(chance, float64(l.DF)) * l.S * math.Sqrt(l.Weight+(x-l.Center)*(x-l.Center)/l.Sxx)
}

type sums struct {
	n                           float64
	meanX, meanY, sxx, sxy, syy float64
}

func sumsOf(points []Point) sums {
	s := sums{n: float64(len(points))}
	if s.n == 0 {
		return s
	}
	for _, p := range points {
		s.meanX += p.Month / s.n
		s.meanY += p.Value / s.n
	}
	for _, p := range points {
		dx, dy := p.Month-s.meanX, p.Value-s.meanY
		s.sxx += dx * dx
		s.sxy += dx * dy
		s.syy += dy * dy
	}
	return s
}

// residual is the sum of squares left after a line with its own slope.
func (s sums) residual() float64 {
	if s.sxx <= 0 {
		return s.syy
	}
	return max(0, s.syy-s.sxy*s.sxy/s.sxx)
}

// fit makes a least squares line. ok is false with fewer than three points or
// when all points have the same month.
func fit(points []Point) (Line, bool) {
	s := sumsOf(points)
	if len(points) < 3 || s.sxx <= 0 {
		return Line{}, false
	}
	slope := s.sxy / s.sxx
	df := len(points) - 2
	return Line{N: len(points), Slope: slope, Intercept: s.meanY - slope*s.meanX, S: math.Sqrt(s.residual() / float64(df)), DF: df,
		Weight: 1 / s.n, Center: s.meanX, Sxx: s.sxx}, true
}

// Models for several batches.
const (
	ModelSeparate = "separate lines"
	ModelParallel = "one slope, own start values"
	ModelCommon   = "one line for all batches"
	ModelSingle   = "one batch"
)

// Pooling is the result of comparing the batches.
type Pooling struct {
	Model     string
	SlopeP    float64 // chance of such different slopes if they were equal
	StartP    float64
	HasSlopeP bool
	HasStartP bool
	Lines     []Line // one per batch
}

// pool compares slopes and then start values of the batches (analysis of
// covariance). Batches are combined when the p value is above the level.
//
//	F = ((SSE reduced - SSE full) / (batches - 1)) / (SSE full / df full)
func pool(points []Point, batches int, level float64) (Pooling, bool) {
	var out Pooling
	groups := make([][]Point, batches)
	for _, p := range points {
		groups[p.Batch] = append(groups[p.Batch], p)
	}
	var single []Line
	full, within := 0.0, sums{}
	for _, g := range groups {
		line, ok := fit(g)
		if !ok {
			return out, false
		}
		single = append(single, line)
		s := sumsOf(g)
		full += s.residual()
		within.n += s.n
		within.sxx += s.sxx
		within.sxy += s.sxy
		within.syy += s.syy
	}
	if batches == 1 {
		return Pooling{Model: ModelSingle, Lines: single}, true
	}
	k := float64(batches)
	dfFull := within.n - 2*k
	parallel := within.residual()
	out.SlopeP, out.HasSlopeP = fTest(parallel-full, k-1, full, dfFull), true
	if out.SlopeP <= level {
		out.Model, out.Lines = ModelSeparate, single
		return out, true
	}
	dfParallel := within.n - k - 1
	all := sumsOf(points)
	out.StartP, out.HasStartP = fTest(all.residual()-parallel, k-1, parallel, dfParallel), true
	if out.StartP <= level {
		out.Model = ModelParallel
		slope, s := within.sxy/within.sxx, math.Sqrt(parallel/dfParallel)
		for _, g := range groups {
			m := sumsOf(g)
			out.Lines = append(out.Lines, Line{N: len(points), Slope: slope, Intercept: m.meanY - slope*m.meanX, S: s, DF: int(dfParallel), Weight: 1 / m.n, Center: m.meanX, Sxx: within.sxx})
		}
		return out, true
	}
	line, _ := fit(points)
	out.Model = ModelCommon
	for range groups {
		out.Lines = append(out.Lines, line)
	}
	return out, true
}

func fTest(extra, dfExtra, rest, dfRest float64) float64 {
	if extra <= 1e-12 {
		return 1
	}
	if rest <= 1e-12 || dfRest <= 0 {
		return 0
	}
	f := extra / dfExtra / (rest / dfRest)
	return betaRatio(dfRest/2, dfExtra/2, dfRest/(dfRest+dfExtra*f))
}

// MaxMonths is the end of the search for a crossing.
const MaxMonths = 120

// confidence returns the level for one side. With one acceptance limit the
// 95 % limit is one-sided. With two limits each side gets 97.5 %.
func confidence(t ProtocolTest) float64 {
	if t.HasLow && t.HasHigh {
		return 0.975
	}
	return 0.95
}

// Lower and Upper are the confidence limits of the mean.
func (l Line) Lower(x float64, t ProtocolTest) float64 { return l.At(x) - l.half(x, confidence(t)) }

// Upper is the upper confidence limit of the mean.
func (l Line) Upper(x float64, t ProtocolTest) float64 { return l.At(x) + l.half(x, confidence(t)) }

// crossing finds the first month at which a confidence limit leaves the
// acceptance limits. found is false when this does not happen in MaxMonths.
func (l Line) crossing(t ProtocolTest) (month float64, found bool) {
	bad := func(x float64) bool {
		return (t.HasLow && l.Lower(x, t) < t.Low-epsilon) || (t.HasHigh && l.Upper(x, t) > t.High+epsilon)
	}
	const step = 0.25
	for x := 0.0; x <= MaxMonths; x += step {
		if !bad(x) {
			continue
		}
		if x == 0 {
			return 0, true
		}
		lo, hi := x-step, x
		for i := 0; i < 40; i++ {
			if mid := (lo + hi) / 2; bad(mid) {
				hi = mid
			} else {
				lo = mid
			}
		}
		return lo, true
	}
	return MaxMonths, false
}

// unusual compares a new value with the prediction interval of the earlier
// points. It needs three earlier time points. The rounding of the results
// limits how small the spread can be.
//
//	line at x +- t * s * sqrt(1 + 1/n + (x - mean)^2 / Sxx)
func unusual(earlier []Point, x, v float64, decimals int, chance float64) (low, high float64, odd bool) {
	months := map[float64]bool{}
	for _, p := range earlier {
		months[p.Month] = true
	}
	l, ok := fit(earlier)
	if !ok || len(months) < 3 {
		return 0, 0, false
	}
	s := max(l.S, math.Pow(10, -float64(decimals))/math.Sqrt(12))
	half := studentQuantile(0.5+chance/200, float64(l.DF)) * s * math.Sqrt(1+l.Weight+(x-l.Center)*(x-l.Center)/l.Sxx)
	low, high = l.At(x)-half, l.At(x)+half
	return low, high, v < low-epsilon || v > high+epsilon
}

// studentQuantile returns t with P(T <= t) = p for p >= 0.5.
func studentQuantile(p, df float64) float64 {
	lo, hi := 0.0, 1.0
	below := func(t float64) float64 { return 1 - betaRatio(df/2, 0.5, df/(df+t*t))/2 }
	for below(hi) < p && hi < 1e6 {
		hi *= 2
	}
	for i := 0; i < 80; i++ {
		if mid := (lo + hi) / 2; below(mid) < p {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}

// betaRatio is the regularised incomplete beta function I_x(a, b), computed
// with its continued fraction (Lentz's method).
func betaRatio(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	if x > (a+1)/(a+b+2) {
		return 1 - betaRatio(b, a, 1-x)
	}
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	front := math.Exp(lab-la-lb+a*math.Log(x)+b*math.Log(1-x)) / a
	const tiny = 1e-300
	c, d := 1.0, 1-(a+b)*x/(a+1)
	if math.Abs(d) < tiny {
		d = tiny
	}
	d = 1 / d
	h := d
	for m := 1.0; m < 500; m++ {
		for _, n := range [2]float64{m * (b - m) * x / ((a + 2*m - 1) * (a + 2*m)), -(a + m) * (a + b + m) * x / ((a + 2*m) * (a + 2*m + 1))} {
			if d = 1 + n*d; math.Abs(d) < tiny {
				d = tiny
			}
			if c = 1 + n/c; math.Abs(c) < tiny {
				c = tiny
			}
			d = 1 / d
			h *= d * c
		}
		if math.Abs(d*c-1) < 1e-14 {
			break
		}
	}
	return front * h
}

// Mean kinetic temperature with the usual activation energy of 83.144 kJ/mol,
// which makes H/R = 10 000 K:
//
//	MKT = (H/R) / -ln(mean of exp(-(H/R)/T))
const activation = 83144 / 8.3144

func kineticTerm(celsius float64) float64 { return math.Exp(-activation / (celsius + 273.15)) }

func kinetic(sum float64, n int) float64 {
	if n == 0 || sum <= 0 {
		return 0
	}
	return activation/-math.Log(sum/float64(n)) - 273.15
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	return (v[(len(v)-1)/2] + v[len(v)/2]) / 2
}
