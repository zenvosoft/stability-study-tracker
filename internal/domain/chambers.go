package domain

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/stability-study-tracker/internal/platform/audit"
	"zenvosoft.com/stability-study-tracker/internal/platform/fault"
	"zenvosoft.com/stability-study-tracker/internal/platform/store"
)

// SaveChamber adds or changes a chamber.
func (s *Service) SaveChamber(actor string, v Chamber) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		if _, err := s.conditions.Get(tx, v.ConditionID); err != nil {
			return fault.Invalid("condition_id", "Choose a condition.")
		}
		if _, dup := s.chambers.First(tx, func(x Chamber) bool { return x.ID != v.ID && same(x.Code, v.Code) }); dup {
			return fault.Invalid("code", "Chamber %s already exists.", v.Code)
		}
		if v.ID != 0 {
			old, err := s.chambers.Get(tx, v.ID)
			if err != nil {
				return err
			}
			inUse := len(s.stored(tx, v.ID, time.Now(), time.Now()))
			if inUse > 0 && old.ConditionID != v.ConditionID {
				return fault.Invalid("condition_id", "Samples are inside (studies: %d). Move them first.", inUse)
			}
			if inUse > 0 && !v.Active {
				return fault.Invalid("active", "Samples are inside (studies: %d). Move them first.", inUse)
			}
			if old.ConditionID != v.ConditionID && (old.OpenID != 0 || !old.OutSince.IsZero()) {
				return fault.Invalid("condition_id", "An excursion is still running.")
			}
			v.LastAt, v.LastTemp, v.LastRH, v.OutSince, v.Range, v.OpenID = old.LastAt, old.LastTemp, old.LastRH, old.OutSince, old.Range, old.OpenID
		}
		return save(s, tx, s.chambers, &v, actor, "chamber", v.Code+", "+v.Location)
	})
	return v.ID, err
}

// Stored is a set of samples that was in a chamber.
type Stored struct {
	Study     Study
	Placement Placement
}

// stored lists the samples of started studies that were in a chamber at any
// moment between two times, following transfers.
func (s *Service) stored(tx *store.Tx, chamberID int64, from, to time.Time) []Stored {
	studies := byID(tx, s.studies)
	moves := map[int64][]Transfer{}
	for _, t := range s.transfers.List(tx, nil) {
		moves[t.PlacementID] = append(moves[t.PlacementID], t)
	}
	var out []Stored
	for _, p := range s.placements.List(tx, nil) {
		st := studies[p.StudyID]
		if st.Status == StudyDraft || st.StartOn.After(to) || (!st.EndedAt.IsZero() && st.EndedAt.Before(from)) {
			continue
		}
		// Walk backwards from the present place.
		here, until, hit := p.ChamberID, time.Time{}, false
		list := moves[p.ID]
		for i := len(list) - 1; i >= -1; i-- {
			since := st.StartOn
			if i >= 0 {
				since = list[i].At
			}
			if here == chamberID && !since.After(to) && (until.IsZero() || !until.Before(from)) {
				hit = true
				break
			}
			if i >= 0 {
				here, until = list[i].FromID, list[i].At
			}
		}
		if hit {
			out = append(out, Stored{st, p})
		}
	}
	return out
}

// Reading is one logger value.
type Reading struct {
	At   time.Time `json:"at"`
	Temp float64   `json:"temp"`
	RH   float64   `json:"rh"`
}

// ReadingResult says what happened to a set of readings.
type ReadingResult struct {
	Stored     int `json:"stored"`
	Skipped    int `json:"skipped"` // not newer than the last reading
	Excursions int `json:"excursions"`
}

// AddReadings updates the daily summary of a chamber and finds excursions. A
// deviation becomes an excursion when it lasts at least the grace time of the
// settings. It ends with the first reading inside the tolerances.
func (s *Service) AddReadings(actor string, chamberID int64, list []Reading) (ReadingResult, error) {
	var res ReadingResult
	sort.SliceStable(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })
	err := s.db.Update(func(tx *store.Tx) error {
		res = ReadingResult{}
		ch, err := s.chambers.Get(tx, chamberID)
		if err != nil {
			return err
		}
		if !ch.Active {
			return fault.Invalid("", "Chamber %s is out of use.", ch.Code)
		}
		cond, err := s.conditions.Get(tx, ch.ConditionID)
		if err != nil {
			return err
		}
		grace := time.Duration(s.config(tx).GraceMinutes) * time.Minute
		days := map[time.Time]*ChamberDay{}
		var open *Excursion
		if ch.OpenID != 0 {
			e, err := s.excursions.Get(tx, ch.OpenID)
			if err != nil {
				return err
			}
			open = &e
		}
		for _, r := range list {
			if r.At.After(time.Now().Add(5 * time.Minute)) {
				return fault.Invalid("", "The reading of %s is in the future. Check the clock of the logger.", r.At.Local().Format("2 Jan 2006 15:04"))
			}
			if r.Temp < -200 || r.Temp > 200 || r.RH < 0 || r.RH > 100 {
				return fault.Invalid("", "The reading of %s is not possible: %s °C, %s %% RH.", r.At.Local().Format("2 Jan 2006 15:04"), num(r.Temp), num(r.RH))
			}
			if !r.At.After(ch.LastAt) {
				res.Skipped++
				continue
			}
			res.Stored++
			ch.LastAt, ch.LastTemp, ch.LastRH = r.At.UTC(), r.Temp, r.RH
			inside := cond.inside(r.Temp, r.RH)
			day := dayOf(r.At)
			d := days[day]
			if d == nil {
				old, ok := s.days.First(tx, func(x ChamberDay) bool { return x.ChamberID == chamberID && x.Day.Equal(day) })
				if !ok {
					old = ChamberDay{ChamberID: chamberID, Day: day, Extremes: Extremes{r.Temp, r.Temp, r.RH, r.RH}}
				}
				d = &old
				days[day] = d
			}
			d.N++
			d.SumTemp += r.Temp
			d.SumRH += r.RH
			d.SumKin += kineticTerm(r.Temp)
			d.Extremes = d.with(r.Temp, r.RH)
			if !inside {
				d.Outside++
				if ch.OutSince.IsZero() {
					ch.OutSince, ch.Range = r.At.UTC(), Extremes{r.Temp, r.Temp, r.RH, r.RH}
				} else {
					ch.Range = ch.Range.with(r.Temp, r.RH)
				}
			}
			if ch.OutSince.IsZero() {
				continue
			}
			if open == nil && r.At.Sub(ch.OutSince) >= grace {
				e := Excursion{ChamberID: chamberID, StartAt: ch.OutSince, Source: "readings"}
				if err := s.excursions.Insert(tx, &e); err != nil {
					return err
				}
				open = &e
				ch.OpenID = e.ID
				res.Excursions++
				if err := s.log.Add(tx, actor, "excursion found", "chamber", chamberID, "from "+ch.OutSince.Local().Format("2 Jan 2006 15:04")); err != nil {
					return err
				}
			}
			if open != nil {
				open.Extremes = ch.Range
				if inside {
					open.EndAt = r.At.UTC()
				}
				if err := s.excursions.Update(tx, open); err != nil {
					return err
				}
			}
			if inside {
				open, ch.OpenID, ch.OutSince, ch.Range = nil, 0, time.Time{}, Extremes{}
			}
		}
		for _, d := range days {
			if d.ID == 0 {
				err = s.days.Insert(tx, d)
			} else {
				err = s.days.Update(tx, d)
			}
			if err != nil {
				return err
			}
		}
		return s.chambers.Update(tx, &ch)
	})
	return res, err
}

// ChamberByCode finds a chamber for another system.
func (s *Service) ChamberByCode(code string) (Chamber, error) {
	return view(s, func(tx *store.Tx) (Chamber, error) {
		c, ok := s.chambers.First(tx, func(x Chamber) bool { return same(x.Code, code) })
		if !ok {
			return c, store.ErrNotFound
		}
		return c, nil
	})
}

// ParseReadings reads a logger file with the columns time, temp and rh. Times
// without a zone are taken as local time.
func ParseReadings(raw []byte) ([]Reading, error) {
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	raw = bytes.ReplaceAll(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")), []byte("\r"), []byte("\n"))
	first, _, _ := bytes.Cut(raw, []byte("\n"))
	r := csv.NewReader(bytes.NewReader(raw))
	r.FieldsPerRecord, r.TrimLeadingSpace = -1, true
	switch {
	case bytes.Contains(first, []byte(";")):
		r.Comma = ';'
	case bytes.Contains(first, []byte("\t")):
		r.Comma = '\t'
	}
	head, err := r.Read()
	if err != nil {
		return nil, fault.Invalid("data", "The file is empty or is not a CSV file.")
	}
	col := map[string]int{}
	for i, h := range head {
		col[strings.ToLower(strings.TrimSpace(h))] = i
	}
	if _, ok := col["time"]; !ok {
		return nil, fault.Invalid("data", "The first line must name the columns time, temp and, if measured, rh.")
	}
	if _, ok := col["temp"]; !ok {
		return nil, fault.Invalid("data", "Column temp is missing.")
	}
	var out []Reading
	for {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fault.Invalid("data", "The file cannot be read: %v", err)
		}
		get := func(name string) string {
			if i, ok := col[name]; ok && i < len(row) {
				return strings.TrimSpace(row[i])
			}
			return ""
		}
		line, _ := r.FieldPos(0)
		at, err := parseTime(get("time"))
		if err != nil {
			return nil, fault.Invalid("data", "Line %d: %q is not a time such as 2026-01-31 14:05.", line, get("time"))
		}
		temp, err := strconv.ParseFloat(get("temp"), 64)
		rh := 0.0
		if err == nil && get("rh") != "" {
			rh, err = strconv.ParseFloat(get("rh"), 64)
		}
		if err != nil || temp != temp || rh != rh {
			return nil, fault.Invalid("data", "Line %d: temperature or humidity is not a number.", line)
		}
		if out = append(out, Reading{at, temp, rh}); len(out) > 100000 {
			return nil, fault.Invalid("data", "One file may have at most 100000 readings.")
		}
	}
	if len(out) == 0 {
		return nil, fault.Invalid("data", "The file has no readings.")
	}
	return out, nil
}

func parseTime(v string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	v = strings.Replace(v, "T", " ", 1)
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, v, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("not a time")
}

// AddExcursion records an excursion that the logger did not see, for example
// a power failure.
func (s *Service) AddExcursion(actor string, v Excursion) error {
	return s.db.Update(func(tx *store.Tx) error {
		ch, err := s.chambers.Get(tx, v.ChamberID)
		if err != nil {
			return err
		}
		if !v.EndAt.After(v.StartAt) || v.EndAt.After(time.Now()) {
			return fault.Invalid("end_at", "The end must be after the start and not in the future.")
		}
		if v.MaxTemp < v.MinTemp || v.MaxRH < v.MinRH {
			return fault.Invalid("max_temp", "The highest value is below the lowest.")
		}
		v.Source = "manual"
		if err := s.excursions.Insert(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "excursion recorded", "chamber", ch.ID, v.StartAt.Local().Format("2 Jan 2006 15:04")+", "+v.Length().Round(time.Minute).String())
	})
}

// Assess records the decision about the samples in an excursion.
func (s *Service) Assess(actor string, id int64, impact, text string) error {
	return s.db.Update(func(tx *store.Tx) error {
		e, err := s.excursions.Get(tx, id)
		if err != nil {
			return err
		}
		if e.EndAt.IsZero() {
			return fault.Invalid("", "The excursion is still running.")
		}
		if e.Impact != "" {
			return fault.Invalid("", "This excursion is already assessed.")
		}
		if impact != ImpactNone && impact != ImpactAffected {
			return fault.Invalid("", "Choose the impact on the samples.")
		}
		e.Impact, e.Assessment, e.AssessedBy, e.AssessedAt = impact, text, actor, time.Now().UTC()
		if err := s.excursions.Update(tx, &e); err != nil {
			return err
		}
		if err := s.log.Add(tx, actor, "assessed excursion: "+impact, "chamber", e.ChamberID, text); err != nil {
			return err
		}
		for _, x := range s.stored(tx, e.ChamberID, e.StartAt, e.EndAt) {
			if err := s.log.Add(tx, actor, "chamber excursion: "+impact, "study", x.Study.ID, text); err != nil {
				return err
			}
		}
		return nil
	})
}

// ExcursionRow is an excursion with the samples that were inside.
type ExcursionRow struct {
	Excursion Excursion
	Chamber   Chamber
	Stored    []Stored
}

func (s *Service) excursionRow(tx *store.Tx, e Excursion, ch Chamber) ExcursionRow {
	end := e.EndAt
	if end.IsZero() {
		end = time.Now()
	}
	return ExcursionRow{e, ch, s.stored(tx, e.ChamberID, e.StartAt, end)}
}

// ChamberRow is a chamber in a list.
type ChamberRow struct {
	Chamber   Chamber
	Condition Condition
	Studies   int
	Stale     bool // no reading for longer than allowed
	Outside   bool
	CheckLate bool
	Open      int // excursions without an assessment
}

// Alarm reports whether somebody should look at the chamber now.
func (r ChamberRow) Alarm() bool { return r.Chamber.Active && (r.Outside || r.Stale) }

func (s *Service) chamberRows(tx *store.Tx) []ChamberRow {
	conds := byID(tx, s.conditions)
	open := map[int64]int{}
	for _, e := range s.excursions.List(tx, func(e Excursion) bool { return e.Impact == "" }) {
		open[e.ChamberID]++
	}
	now := time.Now()
	stale := time.Duration(s.config(tx).StaleHours * float64(time.Hour))
	var out []ChamberRow
	for _, c := range s.chambers.List(tx, nil) {
		r := ChamberRow{Chamber: c, Condition: conds[c.ConditionID], Studies: len(s.stored(tx, c.ID, now, now)), Open: open[c.ID], Outside: !c.OutSince.IsZero()}
		r.Stale = r.Studies > 0 && now.Sub(c.LastAt) > stale
		r.CheckLate = !c.CheckDue.IsZero() && now.After(c.CheckDue.Local().AddDate(0, 0, 1))
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Chamber.Code < out[j].Chamber.Code })
	return out
}

// Chambers lists all chambers.
func (s *Service) Chambers() ([]ChamberRow, error) {
	return view(s, func(tx *store.Tx) ([]ChamberRow, error) { return s.chamberRows(tx), nil })
}

// ChamberView is everything shown on a chamber page.
type ChamberView struct {
	ChamberRow
	Days       []ChamberDay // latest first
	N          int
	Mean, Kin  float64 // of the days shown
	MeanRH     float64
	Extremes   Extremes
	InShare    float64 // percent of readings inside
	Excursions []ExcursionRow
	Inside     []Stored
	History    []audit.Entry
}

// ChamberShowDays is the period of the figures on the chamber page.
const ChamberShowDays = 30

// Chamber loads a chamber page.
func (s *Service) Chamber(id int64) (ChamberView, error) {
	return view(s, func(tx *store.Tx) (ChamberView, error) {
		var v ChamberView
		if _, err := s.chambers.Get(tx, id); err != nil {
			return v, err
		}
		for _, r := range s.chamberRows(tx) {
			if r.Chamber.ID == id {
				v.ChamberRow = r
			}
		}
		now := time.Now()
		from := dayOf(now).AddDate(0, 0, 1-ChamberShowDays)
		v.Days = s.days.List(tx, func(d ChamberDay) bool { return d.ChamberID == id && !d.Day.Before(from) })
		sort.SliceStable(v.Days, func(i, j int) bool { return v.Days[i].Day.After(v.Days[j].Day) })
		sumT, sumRH, sumK, out := 0.0, 0.0, 0.0, 0
		for i, d := range v.Days {
			v.N += d.N
			sumT += d.SumTemp
			sumRH += d.SumRH
			sumK += d.SumKin
			out += d.Outside
			if i == 0 {
				v.Extremes = d.Extremes
			}
			v.Extremes = v.Extremes.with(d.MinTemp, d.MinRH).with(d.MaxTemp, d.MaxRH)
		}
		if v.N > 0 {
			n := float64(v.N)
			v.Mean, v.MeanRH, v.Kin, v.InShare = sumT/n, sumRH/n, kinetic(sumK, v.N), 100*(n-float64(out))/n
		}
		for _, e := range s.excursions.List(tx, func(e Excursion) bool { return e.ChamberID == id }) {
			v.Excursions = append(v.Excursions, s.excursionRow(tx, e, v.Chamber))
		}
		sort.SliceStable(v.Excursions, func(i, j int) bool {
			return v.Excursions[i].Excursion.StartAt.After(v.Excursions[j].Excursion.StartAt)
		})
		v.Inside = s.stored(tx, id, now, now)
		v.History = s.log.For(tx, "chamber", id)
		return v, nil
	})
}

// Excursion returns the chamber of an excursion.
func (s *Service) Excursion(id int64) (Excursion, error) {
	return view(s, func(tx *store.Tx) (Excursion, error) { return s.excursions.Get(tx, id) })
}

// Text sums up a set of readings for the user.
func (r ReadingResult) Text() string {
	return fmt.Sprintf("Readings stored: %d, already known: %d, new excursions: %d.", r.Stored, r.Skipped, r.Excursions)
}
