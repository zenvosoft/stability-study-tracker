// Package domain holds the stability records, the rules that protect them and
// the statistics behind trends and shelf life.
package domain

import (
	"math"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/stability-study-tracker/internal/platform/store"
)

// Kinds of storage conditions.
const (
	LongTerm     = "long-term"
	Intermediate = "intermediate"
	Accelerated  = "accelerated"
	Stress       = "stress"
)

// ConditionKinds lists the accepted kinds.
var ConditionKinds = []string{LongTerm, Intermediate, Accelerated, Stress}

// Protocol states: draft -> approved -> retired.
const (
	ProtocolDraft    = "draft"
	ProtocolApproved = "approved"
	ProtocolRetired  = "retired"
)

// Study states: draft -> running -> completed, and draft or running -> stopped.
const (
	StudyDraft     = "draft"
	StudyRunning   = "running"
	StudyCompleted = "completed"
	StudyStopped   = "stopped"
)

// Pull states: planned -> pulled -> done, and planned -> skipped.
const (
	PullPlanned = "planned"
	PullPulled  = "pulled"
	PullDone    = "done"
	PullSkipped = "skipped"
)

// Decisions about a result outside its limits.
const (
	FindingConfirmed = "confirmed" // the product is really outside
	FindingLabError  = "lab error" // the result is void and the test is repeated
)

// Impact of a chamber excursion.
const (
	ImpactNone     = "none"
	ImpactAffected = "affected"
)

// Settings are the site rules. There is one record.
type Settings struct {
	store.Meta
	Company       string  `json:"company"`
	GraceMinutes  int     `json:"grace_minutes"`  // shorter deviations are door openings
	StaleHours    float64 `json:"stale_hours"`    // no reading for this long is an alarm
	ExtraFactor   float64 `json:"extra_factor"`   // shelf life at most data x factor
	ExtraMonths   int     `json:"extra_months"`   // and at most data + months
	PoolingLevel  float64 `json:"pooling_level"`  // significance level for pooling batches
	OutlierChance float64 `json:"outlier_chance"` // percent of the prediction interval
}

// DefaultSettings apply until a study manager saves other values.
func DefaultSettings() Settings {
	return Settings{GraceMinutes: 30, StaleHours: 4, ExtraFactor: 2, ExtraMonths: 12, PoolingLevel: 0.25, OutlierChance: 95}
}

// Condition is a storage climate, for example 25 C and 60 % relative humidity.
type Condition struct {
	store.Meta
	Code    string  `json:"code"`
	Kind    string  `json:"kind"`
	Temp    float64 `json:"temp"`
	TempTol float64 `json:"temp_tol"`
	Humid   bool    `json:"humid"` // humidity is controlled
	RH      float64 `json:"rh"`
	RHTol   float64 `json:"rh_tol"`
	Active  bool    `json:"active"`
}

// Text describes the climate with tolerances.
func (c Condition) Text() string {
	out := num(c.Temp) + " ± " + num(c.TempTol) + " °C"
	if c.Humid {
		out += ", " + num(c.RH) + " ± " + num(c.RHTol) + " % RH"
	}
	return out
}

// inside reports whether a reading is within the tolerances.
func (c Condition) inside(temp, rh float64) bool {
	return math.Abs(temp-c.Temp) <= c.TempTol+epsilon && (!c.Humid || math.Abs(rh-c.RH) <= c.RHTol+epsilon)
}

// Test is something measured on a sample.
type Test struct {
	store.Meta
	Code     string `json:"code"`
	Name     string `json:"name"`
	Unit     string `json:"unit"`
	Decimals int    `json:"decimals"`
	Numeric  bool   `json:"numeric"` // false: passes or fails, with a remark
	Active   bool   `json:"active"`
}

// Product is what is studied, in one pack.
type Product struct {
	store.Meta
	Code        string `json:"code"`
	Name        string `json:"name"`
	Pack        string `json:"pack"`
	ClaimMonths int    `json:"claim_months"` // shelf life printed on the pack
	Active      bool   `json:"active"`
}

// Label is the number and name together.
func (p Product) Label() string { return p.Code + " " + p.Name }

// Protocol is one version of a study plan. It cannot change once approved.
type Protocol struct {
	store.Meta
	Number     string    `json:"number"`
	Version    int       `json:"version"`
	Title      string    `json:"title"`
	ProductID  int64     `json:"product_id"`
	Status     string    `json:"status"`
	Before     int       `json:"before"`    // days a pull may be early
	After      int       `json:"after"`     // days a pull may be late
	TestDays   int       `json:"test_days"` // days from pull to last result
	Author     string    `json:"author"`
	ApprovedBy string    `json:"approved_by"`
	ApprovedAt time.Time `json:"approved_at"`
}

// Label is the number with the version.
func (p Protocol) Label() string { return p.Number + " v" + strconv.Itoa(p.Version) }

// ProtocolTest is one test of a protocol with its acceptance limits.
type ProtocolTest struct {
	store.Meta
	ProtocolID int64   `json:"protocol_id"`
	TestID     int64   `json:"test_id"`
	HasLow     bool    `json:"has_low"`
	Low        float64 `json:"low"`
	HasHigh    bool    `json:"has_high"`
	High       float64 `json:"high"`
	Units      int     `json:"units"`      // sample units used per pull
	BigChange  float64 `json:"big_change"` // percent change from the start that counts as significant; 0 = not used
}

// Limits describes the acceptance limits.
func (t ProtocolTest) Limits() string {
	switch {
	case t.HasLow && t.HasHigh:
		return num(t.Low) + " to " + num(t.High)
	case t.HasLow:
		return "at least " + num(t.Low)
	case t.HasHigh:
		return "at most " + num(t.High)
	}
	return "no limit"
}

func (t ProtocolTest) inside(v float64) bool {
	return (!t.HasLow || v >= t.Low-epsilon) && (!t.HasHigh || v <= t.High+epsilon)
}

// ProtocolCondition is a condition of a protocol with its pull months. The
// initial test at month 0 belongs to the whole study.
type ProtocolCondition struct {
	store.Meta
	ProtocolID  int64 `json:"protocol_id"`
	ConditionID int64 `json:"condition_id"`
	Months      []int `json:"months"` // ascending; replaced whole
}

// MonthsText lists the pull months.
func (c ProtocolCondition) MonthsText() string {
	out := make([]string, len(c.Months))
	for i, m := range c.Months {
		out[i] = strconv.Itoa(m)
	}
	return strings.Join(out, ", ")
}

// Study is one batch followed over time.
type Study struct {
	store.Meta
	Number     string    `json:"number"`
	ProtocolID int64     `json:"protocol_id"`
	ProductID  int64     `json:"product_id"`
	Batch      string    `json:"batch"`
	MadeOn     time.Time `json:"made_on"`
	StartOn    time.Time `json:"start_on"`
	Purpose    string    `json:"purpose"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	EndedAt    time.Time `json:"ended_at"`
	EndedBy    string    `json:"ended_by"`
}

// Purposes lists the usual reasons for a study.
var Purposes = []string{"registration", "yearly batch", "process change", "pack change", "development", "transport", "other"}

// Placement is the set of samples of a study in one condition.
type Placement struct {
	store.Meta
	StudyID     int64  `json:"study_id"`
	ConditionID int64  `json:"condition_id"`
	ChamberID   int64  `json:"chamber_id"`
	Units       int    `json:"units"`
	Position    string `json:"position"` // shelf, and upright or inverted
}

// Pull is one time point. PlacementID is zero for the initial test.
type Pull struct {
	store.Meta
	StudyID     int64     `json:"study_id"`
	PlacementID int64     `json:"placement_id"`
	Month       int       `json:"month"`
	DueOn       time.Time `json:"due_on"`
	FromDay     time.Time `json:"from_day"`
	ToDay       time.Time `json:"to_day"` // last allowed day
	Status      string    `json:"status"`
	PulledOn    time.Time `json:"pulled_on"`
	PulledBy    string    `json:"pulled_by"`
	Units       int       `json:"units"`
	TestDue     time.Time `json:"test_due"`
	TestedAt    time.Time `json:"tested_at"` // when the last result was entered
	Remark      string    `json:"remark"`    // why late or skipped
}

// Late reports whether a planned pull missed its window.
func (p Pull) Late(now time.Time) bool {
	return p.Status == PullPlanned && !now.Before(p.ToDay.Local().AddDate(0, 0, 1))
}

// Ready reports whether a planned pull may be made today.
func (p Pull) Ready(now time.Time) bool {
	return p.Status == PullPlanned && !now.Before(p.FromDay)
}

// TestLate reports whether results are missing after their deadline.
func (p Pull) TestLate(now time.Time) bool {
	return p.Status == PullPulled && p.TestedAt.IsZero() && !now.Before(p.TestDue.Local().AddDate(0, 0, 1))
}

// Withdrawal is a removal of samples outside the plan.
type Withdrawal struct {
	store.Meta
	PlacementID int64  `json:"placement_id"`
	Units       int    `json:"units"`
	Reason      string `json:"reason"`
	By          string `json:"by"`
}

// Result is one test on one pull. A void result stays on record.
type Result struct {
	store.Meta
	StudyID     int64     `json:"study_id"`
	PullID      int64     `json:"pull_id"`
	TestID      int64     `json:"test_id"`
	Values      []float64 `json:"values"` // single measurements
	Value       float64   `json:"value"`  // mean, rounded to the decimals of the test
	Below       bool      `json:"below"`  // reported as less than Value
	Passed      bool      `json:"passed"` // for tests without a number
	Remark      string    `json:"remark"`
	Outside     bool      `json:"outside"` // outside the acceptance limits
	Unusual     string    `json:"unusual"` // why it does not fit the trend
	EnteredBy   string    `json:"entered_by"`
	EnteredAt   time.Time `json:"entered_at"`
	Finding     string    `json:"finding"` // decision about an outside result
	FindingText string    `json:"finding_text"`
	FindingBy   string    `json:"finding_by"`
	ReviewedBy  string    `json:"reviewed_by"`
	ReviewedAt  time.Time `json:"reviewed_at"`
	Void        bool      `json:"void"`
}

// Spread is the standard deviation of the single measurements.
func (r Result) Spread() float64 {
	n := float64(len(r.Values))
	if n < 2 {
		return 0
	}
	mean, sum := average(r.Values), 0.0
	for _, v := range r.Values {
		sum += (v - mean) * (v - mean)
	}
	return math.Sqrt(sum / (n - 1))
}

// Chamber is a climate chamber or room.
type Chamber struct {
	store.Meta
	Code        string    `json:"code"`
	Location    string    `json:"location"`
	ConditionID int64     `json:"condition_id"`
	CheckDue    time.Time `json:"check_due"` // next calibration or mapping
	Active      bool      `json:"active"`
	LastAt      time.Time `json:"last_at"`
	LastTemp    float64   `json:"last_temp"`
	LastRH      float64   `json:"last_rh"`
	OutSince    time.Time `json:"out_since"` // first reading outside, zero when inside
	Range       Extremes  `json:"range"`     // since OutSince
	OpenID      int64     `json:"open_id"`   // excursion that is still running
}

// Extremes are the lowest and highest readings of a period.
type Extremes struct {
	MinTemp float64 `json:"min_temp"`
	MaxTemp float64 `json:"max_temp"`
	MinRH   float64 `json:"min_rh"`
	MaxRH   float64 `json:"max_rh"`
}

func (e Extremes) with(temp, rh float64) Extremes {
	return Extremes{min(e.MinTemp, temp), max(e.MaxTemp, temp), min(e.MinRH, rh), max(e.MaxRH, rh)}
}

// ChamberDay summarises the readings of one local day.
type ChamberDay struct {
	store.Meta
	ChamberID int64     `json:"chamber_id"`
	Day       time.Time `json:"day"`
	N         int       `json:"n"`
	SumTemp   float64   `json:"sum_temp"`
	SumRH     float64   `json:"sum_rh"`
	SumKin    float64   `json:"sum_kin"` // sum of exp(-H/RT) for the mean kinetic temperature
	Outside   int       `json:"outside"`
	Extremes
}

// MeanTemp is the arithmetic mean of the day.
func (d ChamberDay) MeanTemp() float64 { return d.SumTemp / float64(max(1, d.N)) }

// MeanRH is the mean humidity of the day.
func (d ChamberDay) MeanRH() float64 { return d.SumRH / float64(max(1, d.N)) }

// Kinetic is the mean kinetic temperature of the day.
func (d ChamberDay) Kinetic() float64 { return kinetic(d.SumKin, d.N) }

// Excursion is a period outside the tolerances of a chamber.
type Excursion struct {
	store.Meta
	ChamberID  int64     `json:"chamber_id"`
	StartAt    time.Time `json:"start_at"`
	EndAt      time.Time `json:"end_at"` // zero while it lasts
	Source     string    `json:"source"`
	Impact     string    `json:"impact"`
	Assessment string    `json:"assessment"`
	AssessedBy string    `json:"assessed_by"`
	AssessedAt time.Time `json:"assessed_at"`
	Extremes
}

// Length is the duration so far.
func (e Excursion) Length() time.Duration {
	if e.EndAt.IsZero() {
		return time.Since(e.StartAt)
	}
	return e.EndAt.Sub(e.StartAt)
}

const epsilon = 1e-9

func num(v float64) string { return strconv.FormatFloat(math.Round(v*1e6)/1e6, 'f', -1, 64) }

func same(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }

func average(v []float64) float64 {
	sum := 0.0
	for _, x := range v {
		sum += x
	}
	return sum / float64(max(1, len(v)))
}

// roundTo rounds half away from zero to a number of decimals. The small shift
// keeps values such as 1.005 from falling to the wrong side.
func roundTo(v float64, decimals int) float64 {
	f := math.Pow(10, float64(decimals))
	return math.Round(v*f+math.Copysign(1e-9*max(1, math.Abs(v*f)), v)) / f
}

func dayOf(t time.Time) time.Time {
	l := t.Local()
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.Local)
}

// addMonths keeps the day of the month, or takes the last day when the month
// is shorter: 31 January plus one month is the end of February.
func addMonths(t time.Time, months int) time.Time {
	l := t.Local()
	first := time.Date(l.Year(), l.Month()+time.Month(months), 1, 0, 0, 0, 0, time.Local)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(l.Day(), last)-1)
}
