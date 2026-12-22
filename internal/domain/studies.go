package domain

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/stability-study-tracker/internal/platform/fault"
	"zenvosoft.com/stability-study-tracker/internal/platform/store"
)

// Transfer is a move of samples to another chamber.
type Transfer struct {
	store.Meta
	PlacementID int64     `json:"placement_id"`
	FromID      int64     `json:"from_id"`
	ToID        int64     `json:"to_id"`
	At          time.Time `json:"at"`
	Reason      string    `json:"reason"`
	By          string    `json:"by"`
}

// SaveStudy adds a draft study or changes it. After the start only purpose
// and conclusion can change.
func (s *Service) SaveStudy(actor string, v Study) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		if v.ID != 0 {
			old, err := s.studies.Get(tx, v.ID)
			if err != nil {
				return err
			}
			if old.Status != StudyDraft {
				old.Purpose, old.Conclusion = v.Purpose, v.Conclusion
				v = old
				return save(s, tx, s.studies, &v, actor, "study", v.Number+" purpose and conclusion")
			}
			v.Number, v.Status, v.ProtocolID = old.Number, old.Status, old.ProtocolID
		}
		p, err := s.protocols.Get(tx, v.ProtocolID)
		if err != nil {
			return fault.Invalid("protocol_id", "Choose a protocol.")
		}
		if v.ID == 0 && p.Status != ProtocolApproved {
			return fault.Invalid("protocol_id", "%s is not approved.", p.Label())
		}
		if v.StartOn.Before(v.MadeOn) {
			return fault.Invalid("start_on", "The study starts before the batch was made.")
		}
		if v.StartOn.After(time.Now().AddDate(1, 0, 0)) {
			return fault.Invalid("start_on", "The start is more than one year away.")
		}
		if _, dup := s.studies.First(tx, func(x Study) bool {
			return x.ID != v.ID && x.ProtocolID == v.ProtocolID && same(x.Batch, v.Batch) && x.Status != StudyStopped
		}); dup {
			return fault.Invalid("batch", "Batch %s already has a study on %s.", v.Batch, p.Label())
		}
		v.ProductID = p.ProductID
		if v.ID == 0 {
			prefix := fmt.Sprintf("ST-%d-", time.Now().Year())
			n := s.studies.Count(tx, func(x Study) bool { return strings.HasPrefix(x.Number, prefix) })
			v.Number, v.Status = fmt.Sprintf("%s%03d", prefix, n+1), StudyDraft
		}
		return save(s, tx, s.studies, &v, actor, "study", v.Number+", batch "+v.Batch)
	})
	return v.ID, err
}

// Place sets chamber and number of units for one condition of a draft study.
func (s *Service) Place(actor string, v Placement) error {
	return s.db.Update(func(tx *store.Tx) error {
		st, err := s.studies.Get(tx, v.StudyID)
		if err != nil {
			return err
		}
		if st.Status != StudyDraft {
			return fault.Invalid("", "The study has started. Use a transfer to move samples.")
		}
		plan, err := s.plan(tx, st.ProtocolID)
		if err != nil {
			return err
		}
		need := plan.Needed(v.ConditionID)
		if need == 0 {
			return fault.Invalid("", "This condition is not part of the protocol.")
		}
		if v.Units < need {
			return fault.Invalid("", "The plan needs at least %d units in this condition.", need)
		}
		ch, err := s.chamberFor(tx, v.ChamberID, v.ConditionID)
		if err != nil {
			return err
		}
		if old, ok := s.placements.First(tx, func(x Placement) bool { return x.StudyID == st.ID && x.ConditionID == v.ConditionID }); ok {
			v.Meta = old.Meta
			err = s.placements.Update(tx, &v)
		} else {
			err = s.placements.Insert(tx, &v)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, "placed samples", "study", st.ID, fmt.Sprintf("%d units in %s, %s", v.Units, ch.Code, v.Position))
	})
}

// chamberFor checks that an active chamber runs a condition.
func (s *Service) chamberFor(tx *store.Tx, chamberID, conditionID int64) (Chamber, error) {
	ch, err := s.chambers.Get(tx, chamberID)
	if err != nil {
		return ch, fault.Invalid("", "Choose a chamber.")
	}
	if !ch.Active {
		return ch, fault.Invalid("", "Chamber %s is out of use.", ch.Code)
	}
	if ch.ConditionID != conditionID {
		return ch, fault.Invalid("", "Chamber %s runs a different condition.", ch.Code)
	}
	return ch, nil
}

// StartStudy fixes the plan and creates every pull.
func (s *Service) StartStudy(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		st, err := s.studies.Get(tx, id)
		if err != nil {
			return err
		}
		if st.Status != StudyDraft {
			return fault.Invalid("", "%s is already %s.", st.Number, st.Status)
		}
		if st.StartOn.After(time.Now()) {
			return fault.Invalid("", "The start date is in the future. Start the study on the day the samples go into the chambers.")
		}
		plan, err := s.plan(tx, st.ProtocolID)
		if err != nil {
			return err
		}
		p := plan.Protocol
		add := func(placement int64, month int) error {
			due := addMonths(st.StartOn, month)
			v := Pull{StudyID: id, PlacementID: placement, Month: month, DueOn: due, FromDay: due.AddDate(0, 0, -p.Before), ToDay: due.AddDate(0, 0, p.After), Status: PullPlanned}
			if month == 0 {
				v.FromDay = due
			}
			return s.pulls.Insert(tx, &v)
		}
		if err := add(0, 0); err != nil {
			return err
		}
		for _, c := range plan.Conditions {
			at, ok := s.placements.First(tx, func(x Placement) bool { return x.StudyID == id && x.ConditionID == c.Condition.ID })
			if !ok {
				return fault.Invalid("", "Choose the chamber and the number of units for %s first.", c.Condition.Code)
			}
			if _, err := s.chamberFor(tx, at.ChamberID, at.ConditionID); err != nil {
				return err
			}
			for _, m := range c.Line.Months {
				if err := add(at.ID, m); err != nil {
					return err
				}
			}
		}
		st.Status = StudyRunning
		if err := s.studies.Update(tx, &st); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "started", "study", id, st.Number)
	})
}

// EndStudy completes a study when no pull is open, or stops it early.
func (s *Service) EndStudy(actor string, id int64, stop bool, text string) error {
	return s.db.Update(func(tx *store.Tx) error {
		st, err := s.studies.Get(tx, id)
		if err != nil {
			return err
		}
		if st.Status == StudyCompleted || st.Status == StudyStopped {
			return fault.Invalid("", "%s is already %s.", st.Number, st.Status)
		}
		action := StudyStopped
		if !stop {
			action = StudyCompleted
			if st.Status != StudyRunning {
				return fault.Invalid("", "%s has not started.", st.Number)
			}
			if n := s.pulls.Count(tx, func(p Pull) bool { return p.StudyID == id && (p.Status == PullPlanned || p.Status == PullPulled) }); n > 0 {
				return fault.Invalid("", "Time points still open: %d. Finish or skip them, or stop the study.", n)
			}
		}
		st.Status, st.Conclusion, st.EndedAt, st.EndedBy = action, text, time.Now().UTC(), actor
		if err := s.studies.Update(tx, &st); err != nil {
			return err
		}
		return s.log.Add(tx, actor, action, "study", id, text)
	})
}

// running loads a study in which work can be recorded.
func (s *Service) running(tx *store.Tx, id int64) (Study, error) {
	st, err := s.studies.Get(tx, id)
	if err == nil && st.Status != StudyRunning {
		err = fault.Invalid("", "%s is %s.", st.Number, st.Status)
	}
	return st, err
}

// left is the number of units still in a condition:
// placed - pulled - taken out for other reasons.
func (s *Service) left(tx *store.Tx, p Placement) int {
	n := p.Units
	for _, x := range s.pulls.List(tx, func(x Pull) bool { return x.PlacementID == p.ID }) {
		n -= x.Units
	}
	for _, x := range s.withdrawals.List(tx, func(x Withdrawal) bool { return x.PlacementID == p.ID }) {
		n -= x.Units
	}
	return n
}

// PullSamples records that samples were taken for a time point.
func (s *Service) PullSamples(actor string, id int64, on time.Time, units int, remark string) error {
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.pulls.Get(tx, id)
		if err != nil {
			return err
		}
		st, err := s.running(tx, p.StudyID)
		if err != nil {
			return err
		}
		if p.Status != PullPlanned {
			return fault.Invalid("", "This time point is already %s.", p.Status)
		}
		on = dayOf(on)
		if on.After(time.Now()) {
			return fault.Invalid("pulled_on", "The date is in the future.")
		}
		if on.Before(dayOf(p.FromDay)) {
			return fault.Invalid("pulled_on", "Too early. The window opens on %s.", p.FromDay.Local().Format("2 Jan 2006"))
		}
		plan, err := s.plan(tx, st.ProtocolID)
		if err != nil {
			return err
		}
		if on.After(dayOf(p.ToDay)) && remark == "" {
			return fault.Invalid("remark", "The window closed on %s. Explain why the pull is late.", p.ToDay.Local().Format("2 Jan 2006"))
		}
		if units < plan.UnitsPerPull() && remark == "" {
			return fault.Invalid("remark", "The tests need %d units. Explain why fewer were taken.", plan.UnitsPerPull())
		}
		if p.PlacementID != 0 {
			at, err := s.placements.Get(tx, p.PlacementID)
			if err != nil {
				return err
			}
			if left := s.left(tx, at); units > left {
				return fault.Invalid("units", "Only %d units are left in this condition.", left)
			}
		}
		p.Status, p.PulledOn, p.PulledBy, p.Units, p.Remark = PullPulled, on, actor, units, remark
		p.TestDue = on.AddDate(0, 0, plan.Protocol.TestDays)
		if err := s.pulls.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "pulled", "study", st.ID, fmt.Sprintf("month %d, %d units %s", p.Month, units, remark))
	})
}

// UndoPull corrects a pull that was recorded by mistake.
func (s *Service) UndoPull(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.pulls.Get(tx, id)
		if err != nil {
			return err
		}
		if _, err := s.running(tx, p.StudyID); err != nil {
			return err
		}
		if p.Status != PullPulled && p.Status != PullSkipped {
			return fault.Invalid("", "Only a pulled or skipped time point can be set back.")
		}
		if n := s.results.Count(tx, func(r Result) bool { return r.PullID == id }); n > 0 {
			return fault.Invalid("", "Results are already recorded for this time point.")
		}
		p.Status, p.PulledOn, p.PulledBy, p.Units, p.Remark, p.TestDue = PullPlanned, time.Time{}, "", 0, "", time.Time{}
		if err := s.pulls.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "set back time point", "study", p.StudyID, fmt.Sprintf("month %d: %s", p.Month, reason))
	})
}

// SkipPull leaves a time point out, with a reason.
func (s *Service) SkipPull(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.pulls.Get(tx, id)
		if err != nil {
			return err
		}
		if _, err := s.running(tx, p.StudyID); err != nil {
			return err
		}
		if p.Status != PullPlanned {
			return fault.Invalid("", "This time point is already %s.", p.Status)
		}
		p.Status, p.Remark = PullSkipped, reason
		if err := s.pulls.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "skipped", "study", p.StudyID, fmt.Sprintf("month %d: %s", p.Month, reason))
	})
}

// Withdraw takes samples out of a condition for another purpose.
func (s *Service) Withdraw(v Withdrawal) (int64, error) {
	var study int64
	err := s.db.Update(func(tx *store.Tx) error {
		at, err := s.placements.Get(tx, v.PlacementID)
		if err != nil {
			return err
		}
		study = at.StudyID
		if _, err := s.running(tx, study); err != nil {
			return err
		}
		if left := s.left(tx, at); v.Units > left {
			return fault.Invalid("", "Only %d units are left in this condition.", left)
		}
		if err := s.withdrawals.Insert(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, v.By, "took extra samples", "study", study, strconv.Itoa(v.Units)+" units: "+v.Reason)
	})
	return study, err
}

// Move transfers the samples of a condition to another chamber.
func (s *Service) Move(actor string, placementID, chamberID int64, reason string) (int64, error) {
	var study int64
	err := s.db.Update(func(tx *store.Tx) error {
		at, err := s.placements.Get(tx, placementID)
		if err != nil {
			return err
		}
		study = at.StudyID
		if _, err := s.running(tx, study); err != nil {
			return err
		}
		if at.ChamberID == chamberID {
			return fault.Invalid("", "The samples are already in this chamber.")
		}
		to, err := s.chamberFor(tx, chamberID, at.ConditionID)
		if err != nil {
			return err
		}
		t := Transfer{PlacementID: at.ID, FromID: at.ChamberID, ToID: chamberID, At: time.Now().UTC(), Reason: reason, By: actor}
		if err := s.transfers.Insert(tx, &t); err != nil {
			return err
		}
		at.ChamberID = chamberID
		if err := s.placements.Update(tx, &at); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "moved samples", "study", study, "to "+to.Code+": "+reason)
	})
	return study, err
}

// Entry is what an analyst typed for one test.
type Entry struct {
	TestID int64
	Raw    string
	Remark string
}

// parseValues reads single measurements, or a result such as "<0.05".
func parseValues(raw string) (values []float64, below bool, err error) {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, ",") {
		return nil, false, fault.Invalid("", "use a point for decimals and a space between single values")
	}
	raw, below = strings.CutPrefix(raw, "<")
	for _, x := range strings.Fields(raw) {
		v, err := strconv.ParseFloat(x, 64)
		if err != nil || v < -1e12 || v > 1e12 || v != v {
			return nil, false, fault.Invalid("", "%q is not a number", x)
		}
		values = append(values, v)
	}
	if len(values) == 0 || len(values) > 12 || (below && len(values) > 1) {
		return nil, false, fault.Invalid("", "enter 1 to 12 numbers, or one number after <")
	}
	return values, below, nil
}

// EnterResults stores the results of one time point. Tests left empty stay
// open. A result can be corrected until it is reviewed.
func (s *Service) EnterResults(actor string, pullID int64, entries []Entry) (outside int, err error) {
	err = s.db.Update(func(tx *store.Tx) error {
		outside = 0
		p, err := s.pulls.Get(tx, pullID)
		if err != nil {
			return err
		}
		st, err := s.running(tx, p.StudyID)
		if err != nil {
			return err
		}
		if p.Status == PullPlanned || p.Status == PullSkipped {
			return fault.Invalid("", "Record the pull before the results.")
		}
		plan, err := s.plan(tx, st.ProtocolID)
		if err != nil {
			return err
		}
		n := 0
		for _, e := range entries {
			if strings.TrimSpace(e.Raw) == "" {
				continue
			}
			t, ok := plan.Test(e.TestID)
			if !ok {
				return fault.Invalid("", "This test is not part of the protocol.")
			}
			field := "v_" + strconv.FormatInt(e.TestID, 10)
			r := Result{StudyID: st.ID, PullID: pullID, TestID: e.TestID, Remark: e.Remark, EnteredBy: actor, EnteredAt: time.Now().UTC()}
			if err := s.judge(tx, p, t, e.Raw, field, &r); err != nil {
				return err
			}
			old, exists := s.results.First(tx, func(x Result) bool { return x.PullID == pullID && x.TestID == e.TestID && !x.Void })
			text := t.Test.Name + ": " + e.Raw
			switch {
			case exists && old.ReviewedBy != "":
				return fault.Invalid(field, "%s is already reviewed.", t.Test.Name)
			case exists && old.Finding != "":
				return fault.Invalid(field, "A decision about %s is already recorded.", t.Test.Name)
			case exists:
				r.Meta = old.Meta
				err = s.results.Update(tx, &r)
				text += " (corrected)"
			default:
				err = s.results.Insert(tx, &r)
			}
			if err != nil {
				return err
			}
			if r.Outside {
				outside++
				text += ", outside the limits"
			}
			if err := s.log.Add(tx, actor, "result", "study", st.ID, fmt.Sprintf("month %d, %s", p.Month, text)); err != nil {
				return err
			}
			n++
		}
		if n == 0 {
			return fault.Invalid("", "Enter at least one result.")
		}
		return s.refreshPull(tx, p, plan)
	})
	return outside, err
}

// judge fills in the value and compares it with the limits and the trend. The
// mean is rounded to the decimals of the test before the comparison.
func (s *Service) judge(tx *store.Tx, p Pull, t PlanTest, raw, field string, r *Result) error {
	if !t.Test.Numeric {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "pass":
			r.Passed = true
		case "fail":
			r.Outside = true
		default:
			return fault.Invalid(field, "%s: choose pass or fail.", t.Test.Name)
		}
		return nil
	}
	values, below, err := parseValues(raw)
	if err != nil {
		f, _ := fault.As(err)
		return fault.Invalid(field, "%s: %s.", t.Test.Name, f.Message)
	}
	r.Values, r.Below, r.Value = values, below, roundTo(average(values), t.Test.Decimals)
	if below && t.Line.HasHigh && r.Value > t.Line.High+epsilon {
		return fault.Invalid(field, "%s: the reporting limit is above the acceptance limit %s, so the result proves nothing.", t.Test.Name, num(t.Line.High))
	}
	r.Outside = !t.Line.inside(r.Value)
	if below {
		r.Outside = t.Line.HasLow && r.Value <= t.Line.Low+epsilon
		return nil
	}
	var earlier []Point
	for _, x := range s.series(tx, p.StudyID, p.PlacementID, t.Test.ID, false) {
		if x.Month < float64(p.Month) && !x.Below {
			earlier = append(earlier, x)
		}
	}
	if low, high, odd := unusual(earlier, float64(p.Month), r.Value, t.Test.Decimals, s.config(tx).OutlierChance); odd {
		r.Unusual = fmt.Sprintf("expected %s to %s from the trend", num(roundTo(low, t.Test.Decimals)), num(roundTo(high, t.Test.Decimals)))
	}
	return nil
}

// series collects the valid numeric results of one test in one condition,
// starting with the initial test of the study.
func (s *Service) series(tx *store.Tx, studyID, placementID, testID int64, reviewedOnly bool) []Point {
	months := map[int64]int{}
	for _, p := range s.pulls.List(tx, func(p Pull) bool {
		return p.StudyID == studyID && (p.PlacementID == placementID || p.PlacementID == 0)
	}) {
		months[p.ID] = p.Month
	}
	var out []Point
	for _, r := range s.results.List(tx, func(r Result) bool {
		return r.StudyID == studyID && r.TestID == testID && !r.Void && len(r.Values) > 0 && (!reviewedOnly || r.ReviewedBy != "")
	}) {
		if m, ok := months[r.PullID]; ok {
			out = append(out, Point{Month: float64(m), Value: r.Value, Below: r.Below})
		}
	}
	return out
}

// refreshPull sets the state of a time point from its results.
func (s *Service) refreshPull(tx *store.Tx, p Pull, plan Plan) error {
	entered, reviewed := map[int64]bool{}, map[int64]bool{}
	for _, r := range s.results.List(tx, func(r Result) bool { return r.PullID == p.ID && !r.Void }) {
		entered[r.TestID] = true
		reviewed[r.TestID] = r.ReviewedBy != ""
	}
	full, done := true, true
	for _, t := range plan.Tests {
		full = full && entered[t.Test.ID]
		done = done && reviewed[t.Test.ID]
	}
	switch {
	case !full:
		p.TestedAt = time.Time{}
	case p.TestedAt.IsZero():
		p.TestedAt = time.Now().UTC()
	}
	p.Status = PullPulled
	if done {
		p.Status = PullDone
	}
	return s.pulls.Update(tx, &p)
}

// changeResult loads a valid result, applies fn and stores it with its pull.
func (s *Service) changeResult(id int64, fn func(tx *store.Tx, r *Result) error) (int64, error) {
	var pullID int64
	err := s.db.Update(func(tx *store.Tx) error {
		r, err := s.results.Get(tx, id)
		if err != nil {
			return err
		}
		pullID = r.PullID
		st, err := s.running(tx, r.StudyID)
		if err != nil {
			return err
		}
		if r.Void {
			return fault.Invalid("", "This result is void.")
		}
		if err := fn(tx, &r); err != nil {
			return err
		}
		if err := s.results.Update(tx, &r); err != nil {
			return err
		}
		p, err := s.pulls.Get(tx, pullID)
		if err != nil {
			return err
		}
		plan, err := s.plan(tx, st.ProtocolID)
		if err != nil {
			return err
		}
		return s.refreshPull(tx, p, plan)
	})
	return pullID, err
}

// DecideFinding closes the investigation of a result outside its limits.
func (s *Service) DecideFinding(actor string, id int64, finding, text string) (int64, error) {
	return s.changeResult(id, func(tx *store.Tx, r *Result) error {
		switch {
		case !r.Outside:
			return fault.Invalid("", "This result is inside its limits.")
		case r.Finding != "":
			return fault.Invalid("", "A decision is already recorded.")
		case finding != FindingConfirmed && finding != FindingLabError:
			return fault.Invalid("", "Choose the outcome of the investigation.")
		case r.EnteredBy == actor:
			return fault.Invalid("", "You entered this result. Another person must decide.")
		}
		r.Finding, r.FindingText, r.FindingBy = finding, text, actor
		r.Void = finding == FindingLabError
		return s.log.Add(tx, actor, "investigation: "+finding, "study", r.StudyID, text)
	})
}

func (s *Service) review(tx *store.Tx, actor string, r *Result) error {
	switch {
	case r.ReviewedBy != "":
		return fault.Invalid("", "This result is already reviewed.")
	case r.EnteredBy == actor:
		return fault.Invalid("", "You entered this result. Another person must review it.")
	case r.Outside && r.Finding == "":
		return fault.Invalid("", "The result is outside its limits. Record the outcome of the investigation first.")
	}
	r.ReviewedBy, r.ReviewedAt = actor, time.Now().UTC()
	return s.log.Add(tx, actor, "reviewed result", "study", r.StudyID, fmt.Sprintf("result %d", r.ID))
}

// ReviewResult confirms one result.
func (s *Service) ReviewResult(actor string, id int64) (int64, error) {
	return s.changeResult(id, func(tx *store.Tx, r *Result) error { return s.review(tx, actor, r) })
}

// ReviewPull confirms every result of a time point that can be reviewed.
func (s *Service) ReviewPull(actor string, pullID int64) (int, error) {
	n := 0
	err := s.db.Update(func(tx *store.Tx) error {
		p, err := s.pulls.Get(tx, pullID)
		if err != nil {
			return err
		}
		st, err := s.running(tx, p.StudyID)
		if err != nil {
			return err
		}
		var first error
		for _, r := range s.results.List(tx, func(r Result) bool { return r.PullID == pullID && !r.Void && r.ReviewedBy == "" }) {
			if err := s.review(tx, actor, &r); err != nil {
				if _, ok := fault.As(err); !ok {
					return err
				}
				if first == nil {
					first = err
				}
				continue
			}
			if err := s.results.Update(tx, &r); err != nil {
				return err
			}
			n++
		}
		if n == 0 {
			if first != nil {
				return first
			}
			return fault.Invalid("", "There is nothing to review.")
		}
		plan, err := s.plan(tx, st.ProtocolID)
		if err != nil {
			return err
		}
		return s.refreshPull(tx, p, plan)
	})
	return n, err
}

// ReopenResult takes back a review so that the result can be corrected.
func (s *Service) ReopenResult(actor string, id int64, reason string) (int64, error) {
	return s.changeResult(id, func(tx *store.Tx, r *Result) error {
		if r.ReviewedBy == "" {
			return fault.Invalid("", "This result is not reviewed.")
		}
		r.ReviewedBy, r.ReviewedAt, r.Finding, r.FindingText, r.FindingBy = "", time.Time{}, "", "", ""
		return s.log.Add(tx, actor, "reopened result", "study", r.StudyID, reason)
	})
}
