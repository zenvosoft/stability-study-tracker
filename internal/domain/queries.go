package domain

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/stability-study-tracker/internal/platform/audit"
	"zenvosoft.com/stability-study-tracker/internal/platform/store"
)

// names holds the lookup tables of a page.
type names struct {
	studies    map[int64]Study
	products   map[int64]Product
	conditions map[int64]Condition
	placements map[int64]Placement
	chambers   map[int64]Chamber
	units      map[int64]int // units per pull by protocol
}

func (s *Service) names(tx *store.Tx) names {
	n := names{byID(tx, s.studies), byID(tx, s.products), byID(tx, s.conditions), byID(tx, s.placements), byID(tx, s.chambers), map[int64]int{}}
	for _, t := range s.planTests.List(tx, nil) {
		n.units[t.ProtocolID] += t.Units
	}
	return n
}

// PullRow is a time point with everything needed to find the samples.
type PullRow struct {
	Pull      Pull
	Study     Study
	Product   Product
	Condition Condition // empty for the initial test
	Chamber   Chamber
	Placement Placement
	Units     int // units to take
}

// Where names the storage condition.
func (r PullRow) Where() string {
	if r.Pull.PlacementID == 0 {
		return "Initial test"
	}
	return r.Condition.Code
}

// State is the working state shown to users.
func (r PullRow) State() string {
	now := time.Now()
	switch {
	case r.Pull.Late(now):
		return "missed"
	case r.Pull.Ready(now):
		return "ready"
	case r.Pull.TestLate(now):
		return "test late"
	case r.Pull.Status == PullPulled && !r.Pull.TestedAt.IsZero():
		return "to review"
	case r.Pull.Status == PullPulled:
		return "testing"
	}
	return r.Pull.Status
}

func (n names) row(p Pull) PullRow {
	st := n.studies[p.StudyID]
	at := n.placements[p.PlacementID]
	return PullRow{p, st, n.products[st.ProductID], n.conditions[at.ConditionID], n.chambers[at.ChamberID], at, n.units[st.ProtocolID]}
}

func (s *Service) pullRows(tx *store.Tx, keep func(PullRow) bool) []PullRow {
	n := s.names(tx)
	var out []PullRow
	for _, p := range s.pulls.List(tx, nil) {
		if r := n.row(p); keep(r) {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Pull.DueOn.Before(out[j].Pull.DueOn) })
	return out
}

// Schedule lists the open work of running studies: pulls due in a period, and
// everything overdue before it.
func (s *Service) Schedule(from, to time.Time) ([]PullRow, error) {
	return view(s, func(tx *store.Tx) ([]PullRow, error) {
		return s.pullRows(tx, func(r PullRow) bool {
			return r.Study.Status == StudyRunning && r.Pull.Status == PullPlanned && r.Pull.DueOn.Before(to) && (!r.Pull.DueOn.Before(from) || !r.Pull.ToDay.Before(from))
		}), nil
	})
}

// Load is the work of one month.
type Load struct {
	Month        time.Time
	Pulls, Units int
}

// Workload adds up the planned pulls of the next months.
func (s *Service) Workload(months int) ([]Load, error) {
	return view(s, func(tx *store.Tx) ([]Load, error) {
		now := time.Now()
		first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
		out := make([]Load, months)
		for i := range out {
			out[i].Month = first.AddDate(0, i, 0)
		}
		for _, r := range s.pullRows(tx, func(r PullRow) bool { return r.Study.Status == StudyRunning && r.Pull.Status == PullPlanned }) {
			d := r.Pull.DueOn.Local()
			i := max(0, (d.Year()-first.Year())*12+int(d.Month()-first.Month())) // overdue work counts now
			if i < months {
				out[i].Pulls++
				out[i].Units += r.Units
			}
		}
		return out, nil
	})
}

// StudyRow is a study in a list.
type StudyRow struct {
	Study    Study
	Product  Product
	Protocol Protocol
	Next     Pull // next planned pull
	Done     int
	Total    int
	Outside  int
}

// Age is the number of whole months since the start.
func (r StudyRow) Age() int {
	end := time.Now()
	if !r.Study.EndedAt.IsZero() {
		end = r.Study.EndedAt
	}
	m := 0
	for m < 600 && !addMonths(r.Study.StartOn, m+1).After(end) {
		m++
	}
	return m
}

func (s *Service) studyRows(tx *store.Tx, keep func(Study, Product) bool) []StudyRow {
	products, protocols := byID(tx, s.products), byID(tx, s.protocols)
	outside := map[int64]int{}
	for _, r := range s.results.List(tx, func(r Result) bool { return r.Outside && !r.Void }) {
		outside[r.StudyID]++
	}
	pulls := map[int64][]Pull{}
	for _, p := range s.pulls.List(tx, nil) {
		pulls[p.StudyID] = append(pulls[p.StudyID], p)
	}
	var out []StudyRow
	for _, st := range s.studies.List(tx, nil) {
		if !keep(st, products[st.ProductID]) {
			continue
		}
		r := StudyRow{Study: st, Product: products[st.ProductID], Protocol: protocols[st.ProtocolID], Outside: outside[st.ID], Total: len(pulls[st.ID])}
		for _, p := range pulls[st.ID] {
			if p.Status == PullDone || p.Status == PullSkipped {
				r.Done++
			}
			if p.Status == PullPlanned && (r.Next.ID == 0 || p.DueOn.Before(r.Next.DueOn)) {
				r.Next = p
			}
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Study.ID > out[j].Study.ID })
	return out
}

// Studies lists studies, newest first.
func (s *Service) Studies(search, status string) ([]StudyRow, error) {
	search = strings.ToLower(search)
	return view(s, func(tx *store.Tx) ([]StudyRow, error) {
		return s.studyRows(tx, func(st Study, p Product) bool {
			return (status == "" || st.Status == status) && strings.Contains(strings.ToLower(st.Number+" "+st.Batch+" "+p.Label()+" "+st.Purpose), search)
		}), nil
	})
}

// Spot is one condition of a study with its stock.
type Spot struct {
	Plan      PlanCondition
	Placement Placement
	Chamber   Chamber
	Needed    int // units for the whole plan
	Left      int
	StillNeed int // units for the pulls that are still planned
	Pulls     []PullRow
}

// Short reports whether the units left do not cover the remaining plan.
func (s Spot) Short() bool { return s.Placement.ID != 0 && s.Left < s.StillNeed }

// Cell is one result in the result table.
type Cell struct {
	Result Result
	Has    bool
	Text   string
}

// Matrix is the result table of one condition: tests by months.
type Matrix struct {
	StudyID   int64
	Placed    bool // samples are in a chamber, so there is a trend
	Condition Condition
	Months    []int
	Rows      []MatrixRow
}

// MatrixRow is one test over all months.
type MatrixRow struct {
	Test  PlanTest
	Cells []Cell
}

// StudyView is everything shown on a study page.
type StudyView struct {
	StudyRow
	Plan       Plan
	Initial    []PullRow
	Spots      []Spot
	Matrices   []Matrix
	Excursions []ExcursionRow
	History    []audit.Entry
}

// ResultText prints a result with the decimals of its test.
func ResultText(r Result, t Test) string {
	switch {
	case !t.Numeric && r.Passed:
		return "pass"
	case !t.Numeric:
		return "fail"
	case r.Below:
		return "<" + fmt.Sprintf("%.*f", t.Decimals, r.Value)
	}
	return fmt.Sprintf("%.*f", t.Decimals, r.Value)
}

// Study loads a study page.
func (s *Service) Study(id int64) (StudyView, error) {
	return view(s, func(tx *store.Tx) (StudyView, error) {
		var v StudyView
		st, err := s.studies.Get(tx, id)
		if err != nil {
			return v, err
		}
		v.StudyRow = s.studyRows(tx, func(x Study, _ Product) bool { return x.ID == id })[0]
		if v.Plan, err = s.plan(tx, st.ProtocolID); err != nil {
			return v, err
		}
		rows := s.pullRows(tx, func(r PullRow) bool { return r.Study.ID == id })
		results := map[[2]int64]Result{}
		for _, r := range s.results.List(tx, func(r Result) bool { return r.StudyID == id && !r.Void }) {
			results[[2]int64{r.PullID, r.TestID}] = r
		}
		chambers := byID(tx, s.chambers)
		for _, r := range rows {
			if r.Pull.PlacementID == 0 {
				v.Initial = append(v.Initial, r)
			}
		}
		for _, c := range v.Plan.Conditions {
			sp := Spot{Plan: c, Needed: v.Plan.Needed(c.Condition.ID)}
			if at, ok := s.placements.First(tx, func(x Placement) bool { return x.StudyID == id && x.ConditionID == c.Condition.ID }); ok {
				sp.Placement, sp.Chamber, sp.Left = at, chambers[at.ChamberID], s.left(tx, at)
			}
			m := Matrix{StudyID: id, Condition: c.Condition, Placed: sp.Placement.ID != 0}
			shown := append([]PullRow{}, v.Initial...)
			for _, r := range rows {
				if r.Pull.PlacementID != 0 && r.Pull.PlacementID == sp.Placement.ID {
					sp.Pulls = append(sp.Pulls, r)
					shown = append(shown, r)
					if r.Pull.Status == PullPlanned {
						sp.StillNeed += r.Units
					}
				}
			}
			for _, r := range shown {
				m.Months = append(m.Months, r.Pull.Month)
			}
			for _, t := range v.Plan.Tests {
				line := MatrixRow{Test: t}
				for _, r := range shown {
					res, ok := results[[2]int64{r.Pull.ID, t.Test.ID}]
					cell := Cell{Result: res, Has: ok}
					if ok {
						cell.Text = ResultText(res, t.Test)
					}
					line.Cells = append(line.Cells, cell)
				}
				m.Rows = append(m.Rows, line)
			}
			v.Spots, v.Matrices = append(v.Spots, sp), append(v.Matrices, m)
		}
		if st.Status != StudyDraft {
			for _, e := range s.excursions.List(tx, nil) {
				row := s.excursionRow(tx, e, chambers[e.ChamberID])
				for _, x := range row.Stored {
					if x.Study.ID == id {
						v.Excursions = append(v.Excursions, row)
						break
					}
				}
			}
		}
		v.History = s.log.For(tx, "study", id)
		return v, nil
	})
}

// ResultRow is a result with its test and time point.
type ResultRow struct {
	Result Result
	Test   PlanTest
	Pull   PullRow
}

// Text prints the value.
func (r ResultRow) Text() string { return ResultText(r.Result, r.Test.Test) }

// PullView is everything shown on the page of a time point.
type PullView struct {
	PullRow
	Plan    Plan
	Results []ResultRow // valid ones, in the order of the protocol
	Void    []ResultRow
	Open    []PlanTest // tests without a valid result
	Left    int
}

// Pull loads the page of a time point.
func (s *Service) Pull(id int64) (PullView, error) {
	return view(s, func(tx *store.Tx) (PullView, error) {
		var v PullView
		p, err := s.pulls.Get(tx, id)
		if err != nil {
			return v, err
		}
		v.PullRow = s.names(tx).row(p)
		if v.Plan, err = s.plan(tx, v.Study.ProtocolID); err != nil {
			return v, err
		}
		if p.PlacementID != 0 {
			v.Left = s.left(tx, v.Placement)
		}
		all := s.results.List(tx, func(r Result) bool { return r.PullID == id })
		for _, t := range v.Plan.Tests {
			found := false
			for _, r := range all {
				if r.TestID != t.Test.ID {
					continue
				}
				row := ResultRow{r, t, v.PullRow}
				if r.Void {
					v.Void = append(v.Void, row)
				} else {
					v.Results, found = append(v.Results, row), true
				}
			}
			if !found {
				v.Open = append(v.Open, t)
			}
		}
		return v, nil
	})
}

// ReviewList returns results that wait for an investigation or a review.
func (s *Service) ReviewList() ([]ResultRow, error) {
	return view(s, func(tx *store.Tx) ([]ResultRow, error) { return s.waiting(tx) })
}

func (s *Service) waiting(tx *store.Tx) ([]ResultRow, error) {
	n := s.names(tx)
	pulls := byID(tx, s.pulls)
	plans := map[int64]Plan{}
	var out []ResultRow
	for _, r := range s.results.List(tx, func(r Result) bool { return !r.Void && r.ReviewedBy == "" }) {
		row := ResultRow{Result: r, Pull: n.row(pulls[r.PullID])}
		if row.Pull.Study.Status != StudyRunning {
			continue
		}
		id := row.Pull.Study.ProtocolID
		if _, ok := plans[id]; !ok {
			p, err := s.plan(tx, id)
			if err != nil {
				return nil, err
			}
			plans[id] = p
		}
		row.Test, _ = plans[id].Test(r.TestID)
		out = append(out, row)
	}
	// Results outside the limits first, then the oldest.
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Result, out[j].Result
		if a.Outside != b.Outside {
			return a.Outside
		}
		return a.EnteredAt.Before(b.EnteredAt)
	})
	return out, nil
}

// Trend is one test of one study in one condition.
type Trend struct {
	Study      Study
	Product    Product
	Condition  Condition
	Test       PlanTest
	Points     []Point
	Line       Line
	HasLine    bool
	Crossing   float64
	Crosses    bool
	Change     float64 // percent change of the last result from the first
	HasChange  bool
	Unreviewed int
}

func significant(first, v, limit float64) bool {
	return limit > 0 && first != 0 && math.Abs(v-first)/math.Abs(first)*100 >= limit-1e-9
}

// Trend loads the trend page.
func (s *Service) Trend(studyID, conditionID, testID int64) (Trend, error) {
	return view(s, func(tx *store.Tx) (Trend, error) {
		var v Trend
		var err error
		if v.Study, err = s.studies.Get(tx, studyID); err != nil {
			return v, err
		}
		plan, err := s.plan(tx, v.Study.ProtocolID)
		if err != nil {
			return v, err
		}
		v.Product = plan.Product
		var ok bool
		if v.Test, ok = plan.Test(testID); !ok || !v.Test.Test.Numeric {
			return v, store.ErrNotFound
		}
		at, ok := s.placements.First(tx, func(x Placement) bool { return x.StudyID == studyID && x.ConditionID == conditionID })
		if !ok {
			return v, store.ErrNotFound
		}
		if v.Condition, err = s.conditions.Get(tx, conditionID); err != nil {
			return v, err
		}
		v.Points = s.series(tx, studyID, at.ID, testID, false)
		v.Unreviewed = len(v.Points) - len(s.series(tx, studyID, at.ID, testID, true))
		sort.SliceStable(v.Points, func(i, j int) bool { return v.Points[i].Month < v.Points[j].Month })
		if v.Line, v.HasLine = fit(exact(v.Points)); v.HasLine {
			v.Crossing, v.Crosses = v.Line.crossing(v.Test.Line)
		}
		if n := len(v.Points); n > 1 && v.Points[0].Month == 0 && v.Points[0].Value != 0 && !v.Points[0].Below {
			v.Change, v.HasChange = (v.Points[n-1].Value-v.Points[0].Value)/math.Abs(v.Points[0].Value)*100, true
		}
		return v, nil
	})
}

// exact leaves out results reported as "less than", which would bend the line.
func exact(points []Point) []Point {
	var out []Point
	for _, p := range points {
		if !p.Below {
			out = append(out, p)
		}
	}
	return out
}

// Choice is a combination that can be analysed.
type Choice struct {
	Product   Product
	Condition Condition
	Test      Test
	Batches   int
}

// Batch is one study in a shelf life analysis.
type Batch struct {
	Study    Study
	Points   []Point
	Line     Line
	Crossing float64
	Crosses  bool
	Last     int // last month with a reviewed result
}

// Analysis is the shelf life estimate for a product, condition and test.
type Analysis struct {
	Choice     Choice
	Limits     ProtocolTest
	Mixed      bool // the studies have different limits; the latest are used
	Batches    []Batch
	TooFew     []Study // fewer than three usable results
	Pooling    Pooling
	Ok         bool
	Crossing   float64 // the earliest one
	Crosses    bool
	Data       int      // months covered by every batch
	Cap        float64  // longest shelf life the data may support
	Changes    []string // significant changes at accelerated conditions
	Supported  int      // whole months
	Settings   Settings
	Unreviewed int
}

// Choices lists what can be analysed.
func (s *Service) Choices() ([]Choice, error) {
	return view(s, func(tx *store.Tx) ([]Choice, error) {
		type key struct{ product, condition, test int64 }
		count := map[key]*Choice{}
		var order []key
		plans := map[int64]Plan{}
		for _, st := range s.studies.List(tx, func(st Study) bool { return st.Status != StudyDraft }) {
			if _, ok := plans[st.ProtocolID]; !ok {
				p, err := s.plan(tx, st.ProtocolID)
				if err != nil {
					return nil, err
				}
				plans[st.ProtocolID] = p
			}
			p := plans[st.ProtocolID]
			for _, c := range p.Conditions {
				for _, t := range p.Tests {
					if !t.Test.Numeric || (!t.Line.HasLow && !t.Line.HasHigh) {
						continue
					}
					k := key{st.ProductID, c.Condition.ID, t.Test.ID}
					if count[k] == nil {
						count[k] = &Choice{Product: p.Product, Condition: c.Condition, Test: t.Test}
						order = append(order, k)
					}
					count[k].Batches++
				}
			}
		}
		out := make([]Choice, 0, len(order))
		for _, k := range order {
			out = append(out, *count[k])
		}
		sort.SliceStable(out, func(i, j int) bool {
			a, b := out[i], out[j]
			if a.Product.Code != b.Product.Code {
				return a.Product.Code < b.Product.Code
			}
			if a.Condition.Code != b.Condition.Code {
				return a.Condition.Code < b.Condition.Code
			}
			return a.Test.Code < b.Test.Code
		})
		return out, nil
	})
}

// Analyse estimates the shelf life from the reviewed results of all batches.
//
// The shelf life ends where the confidence limit of the mean leaves the
// acceptance limits. It is capped by the data: at most data x factor and at
// most data + months. Without long-term storage, or after a significant change
// at accelerated conditions, nothing is added beyond the data.
func (s *Service) Analyse(productID, conditionID, testID int64) (Analysis, error) {
	return view(s, func(tx *store.Tx) (Analysis, error) {
		v := Analysis{Settings: s.config(tx)}
		var err error
		if v.Choice.Product, err = s.products.Get(tx, productID); err != nil {
			return v, err
		}
		if v.Choice.Condition, err = s.conditions.Get(tx, conditionID); err != nil {
			return v, err
		}
		if v.Choice.Test, err = s.tests.Get(tx, testID); err != nil {
			return v, err
		}
		first := true
		var all []Point
		for _, st := range s.studies.List(tx, func(x Study) bool { return x.ProductID == productID && x.Status != StudyDraft }) {
			plan, err := s.plan(tx, st.ProtocolID)
			if err != nil {
				return v, err
			}
			t, ok := plan.Test(testID)
			at, placed := s.placements.First(tx, func(x Placement) bool { return x.StudyID == st.ID && x.ConditionID == conditionID })
			if !ok || !placed {
				continue
			}
			if !first && t.Line.Limits() != v.Limits.Limits() {
				v.Mixed = true
			}
			v.Limits, first = t.Line, false
			every := s.series(tx, st.ID, at.ID, testID, false)
			points := exact(s.series(tx, st.ID, at.ID, testID, true))
			v.Unreviewed += len(exact(every)) - len(points)
			b := Batch{Study: st, Points: points}
			for i := range points {
				points[i].Batch = len(v.Batches)
				b.Last = max(b.Last, int(points[i].Month))
			}
			if _, ok := fit(points); !ok {
				v.TooFew = append(v.TooFew, st)
				continue
			}
			v.Batches = append(v.Batches, b)
			all = append(all, points...)
			v.Changes = append(v.Changes, s.acceleratedChanges(tx, st, plan)...)
		}
		if len(v.Batches) == 0 {
			return v, nil
		}
		if v.Pooling, v.Ok = pool(all, len(v.Batches), v.Settings.PoolingLevel); !v.Ok {
			return v, nil
		}
		v.Crossing, v.Data = MaxMonths, v.Batches[0].Last
		for i := range v.Batches {
			b := &v.Batches[i]
			b.Line = v.Pooling.Lines[i]
			b.Crossing, b.Crosses = b.Line.crossing(v.Limits)
			v.Crosses = v.Crosses || b.Crosses
			v.Crossing, v.Data = min(v.Crossing, b.Crossing), min(v.Data, b.Last)
		}
		v.Cap = float64(v.Data)
		if v.Choice.Condition.Kind == LongTerm && len(v.Changes) == 0 {
			v.Cap = min(v.Cap*v.Settings.ExtraFactor, v.Cap+float64(v.Settings.ExtraMonths))
		}
		v.Supported = int(math.Floor(min(v.Crossing, v.Cap) + 1e-6))
		return v, nil
	})
}

// acceleratedChanges lists results of a study at accelerated conditions that
// are outside the limits or changed too much from the start.
func (s *Service) acceleratedChanges(tx *store.Tx, st Study, plan Plan) []string {
	var out []string
	for _, c := range plan.Conditions {
		if c.Condition.Kind != Accelerated {
			continue
		}
		at, ok := s.placements.First(tx, func(x Placement) bool { return x.StudyID == st.ID && x.ConditionID == c.Condition.ID })
		if !ok {
			continue
		}
		months := map[int64]int{}
		for _, p := range s.pulls.List(tx, func(p Pull) bool { return p.PlacementID == at.ID }) {
			months[p.ID] = p.Month
		}
		for _, t := range plan.Tests {
			start := 0.0
			for _, p := range s.series(tx, st.ID, at.ID, t.Test.ID, false) {
				if p.Month == 0 && !p.Below {
					start = p.Value
				}
			}
			for _, r := range s.results.List(tx, func(r Result) bool { return r.StudyID == st.ID && r.TestID == t.Test.ID && !r.Void }) {
				m, here := months[r.PullID]
				if here && (r.Outside || (t.Test.Numeric && !r.Below && significant(start, r.Value, t.Line.BigChange))) {
					out = append(out, fmt.Sprintf("%s, batch %s, %s, month %d: %s", c.Condition.Code, st.Batch, t.Test.Name, m, ResultText(r, t.Test)))
				}
			}
		}
	}
	return out
}

// Dashboard is the overview of open work.
type Dashboard struct {
	Running    int
	Ready      []PullRow // window open now
	Missed     []PullRow
	Soon       []PullRow // window opens within 14 days
	TestLate   []PullRow
	Testing    int
	ToReview   int
	Outside    []ResultRow // without a decision
	Unusual    []ResultRow
	Chambers   []ChamberRow // with an alarm
	Unassessed []ExcursionRow
	HasStudies bool
}

// Dashboard loads the overview.
func (s *Service) Dashboard() (Dashboard, error) {
	return view(s, func(tx *store.Tx) (Dashboard, error) {
		var d Dashboard
		now := time.Now()
		d.HasStudies = s.studies.Count(tx, nil) > 0
		d.Running = s.studies.Count(tx, func(x Study) bool { return x.Status == StudyRunning })
		for _, r := range s.pullRows(tx, func(r PullRow) bool { return r.Study.Status == StudyRunning }) {
			switch {
			case r.Pull.Late(now):
				d.Missed = append(d.Missed, r)
			case r.Pull.Ready(now):
				d.Ready = append(d.Ready, r)
			case r.Pull.Status == PullPlanned && r.Pull.FromDay.Before(now.AddDate(0, 0, 14)):
				d.Soon = append(d.Soon, r)
			case r.Pull.TestLate(now):
				d.TestLate = append(d.TestLate, r)
			case r.Pull.Status == PullPulled && r.Pull.TestedAt.IsZero():
				d.Testing++
			}
		}
		wait, err := s.waiting(tx)
		if err != nil {
			return d, err
		}
		for _, r := range wait {
			switch {
			case r.Result.Outside && r.Result.Finding == "":
				d.Outside = append(d.Outside, r)
			default:
				d.ToReview++
			}
			if r.Result.Unusual != "" {
				d.Unusual = append(d.Unusual, r)
			}
		}
		for _, c := range s.chamberRows(tx) {
			if c.Alarm() {
				d.Chambers = append(d.Chambers, c)
			}
		}
		chambers := byID(tx, s.chambers)
		for _, e := range s.excursions.List(tx, func(e Excursion) bool { return e.Impact == "" }) {
			d.Unassessed = append(d.Unassessed, s.excursionRow(tx, e, chambers[e.ChamberID]))
		}
		return d, nil
	})
}

// Report compares plan and work for the time points due in a period.
type Report struct {
	Due, OnTime, LatePulls, Missed, Skipped int
	Tested, TestedOnTime                    int
	Outside, Confirmed, LabErrors           int
	MedianDays                              float64 // pull to last result
	HasDays                                 bool
	Late                                    []PullRow
}

// PullShare = pulled inside the window / (pulled + missed) x 100.
func (r Report) PullShare() float64 {
	return percent(r.OnTime, r.OnTime+r.LatePulls+r.Missed)
}

// TestShare = tested inside the time limit / tested or overdue x 100.
func (r Report) TestShare() float64 { return percent(r.TestedOnTime, r.Tested) }

func percent(part, whole int) float64 {
	if whole == 0 {
		return 0
	}
	return float64(part) / float64(whole) * 100
}

// Report builds the report for a period.
func (s *Service) Report(from, to time.Time) (Report, error) {
	return view(s, func(tx *store.Tx) (Report, error) {
		var v Report
		var took []float64
		now := time.Now()
		for _, r := range s.pullRows(tx, func(r PullRow) bool { return !r.Pull.DueOn.Before(from) && r.Pull.DueOn.Before(to) }) {
			p := r.Pull
			if p.Status == PullPlanned && (r.Study.Status != StudyRunning || !p.Late(now)) {
				continue // still in time, or the study was stopped
			}
			v.Due++
			switch {
			case p.Status == PullSkipped:
				v.Skipped++
				continue
			case p.Status == PullPlanned:
				v.Missed++
				v.Late = append(v.Late, r)
				continue
			case p.PulledOn.After(p.ToDay):
				v.LatePulls++
				v.Late = append(v.Late, r)
			default:
				v.OnTime++
			}
			end := p.TestDue.Local().AddDate(0, 0, 1)
			switch {
			case !p.TestedAt.IsZero():
				v.Tested++
				if p.TestedAt.Before(end) {
					v.TestedOnTime++
				}
				took = append(took, p.TestedAt.Sub(p.PulledOn).Hours()/24)
			case p.TestLate(now):
				v.Tested++
			}
		}
		for _, r := range s.results.List(tx, func(r Result) bool {
			return r.Outside && !r.EnteredAt.Before(from) && r.EnteredAt.Before(to)
		}) {
			v.Outside++
			switch r.Finding {
			case FindingConfirmed:
				v.Confirmed++
			case FindingLabError:
				v.LabErrors++
			}
		}
		v.MedianDays, v.HasDays = median(took), len(took) > 0
		return v, nil
	})
}

// FindPull finds a time point for another system by study number or ID,
// condition code and month. An empty condition means the initial test.
func (s *Service) FindPull(number, condition string, month int) (PullView, error) {
	id, err := view(s, func(tx *store.Tx) (int64, error) {
		rows := s.pullRows(tx, func(r PullRow) bool {
			return (same(r.Study.Number, number) || strconv.FormatInt(r.Study.ID, 10) == number) && r.Pull.Month == month && same(r.Condition.Code, condition)
		})
		if len(rows) == 0 {
			return 0, store.ErrNotFound
		}
		return rows[0].Pull.ID, nil
	})
	if err != nil {
		return PullView{}, err
	}
	return s.Pull(id)
}
