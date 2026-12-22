package domain

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/stability-study-tracker/internal/platform/audit"
	"zenvosoft.com/stability-study-tracker/internal/platform/fault"
	"zenvosoft.com/stability-study-tracker/internal/platform/store"
)

// Service is the entry point to all stability operations.
type Service struct {
	db          *store.DB
	log         *audit.Log
	settings    *store.Table[Settings, *Settings]
	conditions  *store.Table[Condition, *Condition]
	tests       *store.Table[Test, *Test]
	products    *store.Table[Product, *Product]
	protocols   *store.Table[Protocol, *Protocol]
	planTests   *store.Table[ProtocolTest, *ProtocolTest]
	planConds   *store.Table[ProtocolCondition, *ProtocolCondition]
	studies     *store.Table[Study, *Study]
	placements  *store.Table[Placement, *Placement]
	transfers   *store.Table[Transfer, *Transfer]
	pulls       *store.Table[Pull, *Pull]
	withdrawals *store.Table[Withdrawal, *Withdrawal]
	results     *store.Table[Result, *Result]
	chambers    *store.Table[Chamber, *Chamber]
	days        *store.Table[ChamberDay, *ChamberDay]
	excursions  *store.Table[Excursion, *Excursion]
}

// New registers the tables.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db: db, log: log,
		settings:    store.NewTable[Settings](db, "settings"),
		conditions:  store.NewTable[Condition](db, "conditions"),
		tests:       store.NewTable[Test](db, "tests"),
		products:    store.NewTable[Product](db, "products"),
		protocols:   store.NewTable[Protocol](db, "protocols"),
		planTests:   store.NewTable[ProtocolTest](db, "protocol_tests"),
		planConds:   store.NewTable[ProtocolCondition](db, "protocol_conditions"),
		studies:     store.NewTable[Study](db, "studies"),
		placements:  store.NewTable[Placement](db, "placements"),
		transfers:   store.NewTable[Transfer](db, "transfers"),
		pulls:       store.NewTable[Pull](db, "pulls"),
		withdrawals: store.NewTable[Withdrawal](db, "withdrawals"),
		results:     store.NewTable[Result](db, "results"),
		chambers:    store.NewTable[Chamber](db, "chambers"),
		days:        store.NewTable[ChamberDay](db, "chamber_days"),
		excursions:  store.NewTable[Excursion](db, "excursions"),
	}
}

func (s *Service) config(tx *store.Tx) Settings {
	if v, ok := s.settings.First(tx, nil); ok {
		return v
	}
	return DefaultSettings()
}

// view reads one value in its own transaction.
func view[T any](s *Service, fn func(tx *store.Tx) (T, error)) (T, error) {
	var out T
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		out, err = fn(tx)
		return err
	})
	return out, err
}

type row[T any] interface {
	*T
	GetMeta() *store.Meta
}

// save inserts or updates a record and writes the audit entry.
func save[T any, P row[T]](s *Service, tx *store.Tx, t *store.Table[T, P], v P, actor, entity, text string) error {
	m := v.GetMeta()
	action := "changed"
	if m.ID == 0 {
		action = "created"
		if err := t.Insert(tx, v); err != nil {
			return err
		}
	} else {
		old, err := t.Get(tx, m.ID)
		if err != nil {
			return err
		}
		*m = *P(&old).GetMeta()
		if err := t.Update(tx, v); err != nil {
			return err
		}
	}
	return s.log.Add(tx, actor, action, entity, m.ID, text)
}

func byID[T any, P row[T]](tx *store.Tx, t *store.Table[T, P]) map[int64]T {
	out := map[int64]T{}
	for _, v := range t.List(tx, nil) {
		out[P(&v).GetMeta().ID] = v
	}
	return out
}

// Settings returns the site rules.
func (s *Service) Settings() (Settings, error) {
	return view(s, func(tx *store.Tx) (Settings, error) { return s.config(tx), nil })
}

// SaveSettings stores the site rules.
func (s *Service) SaveSettings(actor string, v Settings) error {
	return s.db.Update(func(tx *store.Tx) error {
		if old, ok := s.settings.First(tx, nil); ok {
			v.ID = old.ID
		}
		return save(s, tx, s.settings, &v, actor, "settings", "Site rules")
	})
}

// Masters is all master data, sorted by code.
type Masters struct {
	Conditions []Condition
	Tests      []Test
	Products   []Product
}

// Masters loads the master data.
func (s *Service) Masters() (Masters, error) {
	return view(s, func(tx *store.Tx) (Masters, error) {
		m := Masters{s.conditions.List(tx, nil), s.tests.List(tx, nil), s.products.List(tx, nil)}
		sort.SliceStable(m.Conditions, func(i, j int) bool { return m.Conditions[i].Code < m.Conditions[j].Code })
		sort.SliceStable(m.Tests, func(i, j int) bool { return m.Tests[i].Code < m.Tests[j].Code })
		sort.SliceStable(m.Products, func(i, j int) bool { return m.Products[i].Code < m.Products[j].Code })
		return m, nil
	})
}

// SaveCondition adds or changes a condition. The climate is fixed once a
// chamber uses it, because recorded excursions depend on it.
func (s *Service) SaveCondition(actor string, v Condition) error {
	if !v.Humid {
		v.RH, v.RHTol = 0, 0
	} else if v.RHTol <= 0 {
		return fault.Invalid("rh_tol", "Enter the humidity tolerance.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.conditions.First(tx, func(x Condition) bool { return x.ID != v.ID && same(x.Code, v.Code) }); dup {
			return fault.Invalid("code", "Condition %s already exists.", v.Code)
		}
		if v.ID != 0 {
			old, err := s.conditions.Get(tx, v.ID)
			if err != nil {
				return err
			}
			if old.Text() != v.Text() && s.chambers.Count(tx, func(c Chamber) bool { return c.ConditionID == v.ID }) > 0 {
				return fault.Invalid("temp", "Chambers already use this climate. Add a new condition instead.")
			}
		}
		return save(s, tx, s.conditions, &v, actor, "condition", v.Code+": "+v.Text())
	})
}

// SaveTest adds or changes a test. Decimals and type are fixed once results exist.
func (s *Service) SaveTest(actor string, v Test) error {
	return s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.tests.First(tx, func(x Test) bool { return x.ID != v.ID && same(x.Code, v.Code) }); dup {
			return fault.Invalid("code", "Test %s already exists.", v.Code)
		}
		if v.ID != 0 {
			old, err := s.tests.Get(tx, v.ID)
			if err != nil {
				return err
			}
			if (old.Numeric != v.Numeric || old.Decimals != v.Decimals || old.Unit != v.Unit) && s.planTests.Count(tx, func(x ProtocolTest) bool { return x.TestID == v.ID }) > 0 {
				return fault.Invalid("decimals", "Protocols already use this test. Add a new test instead of changing type, unit or decimals.")
			}
		}
		return save(s, tx, s.tests, &v, actor, "test", v.Code+" "+v.Name)
	})
}

// SaveProduct adds or changes a product.
func (s *Service) SaveProduct(actor string, v Product) error {
	return s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.products.First(tx, func(x Product) bool { return x.ID != v.ID && same(x.Code, v.Code) }); dup {
			return fault.Invalid("code", "Product %s already exists.", v.Code)
		}
		return save(s, tx, s.products, &v, actor, "product", v.Label()+", "+v.Pack)
	})
}

// PlanTest is a protocol test with its name.
type PlanTest struct {
	Line ProtocolTest
	Test Test
}

// PlanCondition is a protocol condition with its climate.
type PlanCondition struct {
	Line      ProtocolCondition
	Condition Condition
}

// Plan is a protocol with everything in it.
type Plan struct {
	Protocol   Protocol
	Product    Product
	Tests      []PlanTest
	Conditions []PlanCondition
}

// UnitsPerPull is the sum of the units of all tests.
func (p Plan) UnitsPerPull() int {
	n := 0
	for _, t := range p.Tests {
		n += t.Line.Units
	}
	return n
}

// Needed is the number of units to place in a condition: pulls x units per pull.
func (p Plan) Needed(conditionID int64) int {
	for _, c := range p.Conditions {
		if c.Line.ConditionID == conditionID {
			return len(c.Line.Months) * p.UnitsPerPull()
		}
	}
	return 0
}

// Test finds a test line of the plan.
func (p Plan) Test(id int64) (PlanTest, bool) {
	for _, t := range p.Tests {
		if t.Test.ID == id {
			return t, true
		}
	}
	return PlanTest{}, false
}

func (s *Service) plan(tx *store.Tx, id int64) (Plan, error) {
	var p Plan
	var err error
	if p.Protocol, err = s.protocols.Get(tx, id); err != nil {
		return p, err
	}
	if p.Product, err = s.products.Get(tx, p.Protocol.ProductID); err != nil {
		return p, err
	}
	for _, l := range s.planTests.List(tx, func(x ProtocolTest) bool { return x.ProtocolID == id }) {
		t, err := s.tests.Get(tx, l.TestID)
		if err != nil {
			return p, err
		}
		p.Tests = append(p.Tests, PlanTest{l, t})
	}
	for _, l := range s.planConds.List(tx, func(x ProtocolCondition) bool { return x.ProtocolID == id }) {
		c, err := s.conditions.Get(tx, l.ConditionID)
		if err != nil {
			return p, err
		}
		p.Conditions = append(p.Conditions, PlanCondition{l, c})
	}
	return p, nil
}

// Protocol loads a protocol page.
func (s *Service) Protocol(id int64) (Plan, []audit.Entry, error) {
	var hist []audit.Entry
	p, err := view(s, func(tx *store.Tx) (Plan, error) {
		hist = s.log.For(tx, "protocol", id)
		return s.plan(tx, id)
	})
	return p, hist, err
}

// ProtocolRow is a protocol in a list.
type ProtocolRow struct {
	Protocol Protocol
	Product  Product
	Studies  int
}

// Protocols lists protocols, newest first.
func (s *Service) Protocols(search, status string) ([]ProtocolRow, error) {
	search = strings.ToLower(search)
	return view(s, func(tx *store.Tx) ([]ProtocolRow, error) {
		products := byID(tx, s.products)
		used := map[int64]int{}
		for _, x := range s.studies.List(tx, nil) {
			used[x.ProtocolID]++
		}
		var out []ProtocolRow
		for _, p := range s.protocols.List(tx, nil) {
			prod := products[p.ProductID]
			if (status == "" || p.Status == status) && strings.Contains(strings.ToLower(p.Number+" "+p.Title+" "+prod.Label()), search) {
				out = append(out, ProtocolRow{p, prod, used[p.ID]})
			}
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Protocol.ID > out[j].Protocol.ID })
		return out, nil
	})
}

// draft loads a protocol that can still change.
func (s *Service) draft(tx *store.Tx, id int64) (Protocol, error) {
	p, err := s.protocols.Get(tx, id)
	if err == nil && p.Status != ProtocolDraft {
		err = fault.Invalid("", "%s is %s and cannot change. Make a new version.", p.Label(), p.Status)
	}
	return p, err
}

// SaveProtocol adds a draft or changes its head data.
func (s *Service) SaveProtocol(actor string, v Protocol) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		if _, err := s.products.Get(tx, v.ProductID); err != nil {
			return fault.Invalid("product_id", "Choose a product.")
		}
		if v.ID == 0 {
			if _, dup := s.protocols.First(tx, func(x Protocol) bool { return same(x.Number, v.Number) }); dup {
				return fault.Invalid("number", "Protocol %s already exists. Open it and make a new version.", v.Number)
			}
			v.Version, v.Status, v.Author = 1, ProtocolDraft, actor
		} else {
			old, err := s.draft(tx, v.ID)
			if err != nil {
				return err
			}
			if !same(old.Number, v.Number) {
				return fault.Invalid("number", "The number of a protocol stays the same.")
			}
			v.Version, v.Status, v.Author = old.Version, old.Status, actor
		}
		return save(s, tx, s.protocols, &v, actor, "protocol", v.Label()+" "+v.Title)
	})
	return v.ID, err
}

// AddPlanTest adds a test with limits to a draft.
func (s *Service) AddPlanTest(actor string, v ProtocolTest) error {
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.draft(tx, v.ProtocolID)
		if err != nil {
			return err
		}
		t, err := s.tests.Get(tx, v.TestID)
		if err != nil || !t.Active {
			return fault.Invalid("test_id", "Choose an active test.")
		}
		if _, dup := s.planTests.First(tx, func(x ProtocolTest) bool { return x.ProtocolID == p.ID && x.TestID == t.ID }); dup {
			return fault.Invalid("test_id", "%s is already in the protocol.", t.Name)
		}
		if !t.Numeric && (v.HasLow || v.HasHigh || v.BigChange > 0) {
			return fault.Invalid("low", "%s passes or fails. It has no numeric limits.", t.Name)
		}
		if v.HasLow && v.HasHigh && v.Low >= v.High {
			return fault.Invalid("high", "The upper limit must be above the lower limit.")
		}
		if err := s.planTests.Insert(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "added test", "protocol", p.ID, t.Name+": "+v.Limits())
	})
}

// RemovePlanTest takes a test out of a draft and returns the protocol.
func (s *Service) RemovePlanTest(actor string, id int64) (int64, error) {
	var back int64
	err := s.db.Update(func(tx *store.Tx) error {
		v, err := s.planTests.Get(tx, id)
		if err != nil {
			return err
		}
		back = v.ProtocolID
		if _, err := s.draft(tx, back); err != nil {
			return err
		}
		if err := s.planTests.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "removed test", "protocol", back, strconv.FormatInt(v.TestID, 10))
	})
	return back, err
}

// ParseMonths reads a list such as "3, 6, 9, 12, 18, 24".
func ParseMonths(text string) ([]int, error) {
	seen := map[int]bool{}
	var out []int
	for _, x := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		m, err := strconv.Atoi(x)
		if err != nil || m < 1 || m > MaxMonths {
			return nil, fault.Invalid("months", "Months must be whole numbers from 1 to %d, for example 3, 6, 9, 12. Month 0 is added to every study.", MaxMonths)
		}
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return nil, fault.Invalid("months", "Enter at least one month.")
	}
	sort.Ints(out)
	return out, nil
}

// AddPlanCondition adds a condition with its pull months to a draft.
func (s *Service) AddPlanCondition(actor string, v ProtocolCondition) error {
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.draft(tx, v.ProtocolID)
		if err != nil {
			return err
		}
		c, err := s.conditions.Get(tx, v.ConditionID)
		if err != nil || !c.Active {
			return fault.Invalid("condition_id", "Choose an active condition.")
		}
		if _, dup := s.planConds.First(tx, func(x ProtocolCondition) bool { return x.ProtocolID == p.ID && x.ConditionID == c.ID }); dup {
			return fault.Invalid("condition_id", "%s is already in the protocol.", c.Code)
		}
		if err := s.planConds.Insert(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "added condition", "protocol", p.ID, c.Code+", months "+v.MonthsText())
	})
}

// RemovePlanCondition takes a condition out of a draft.
func (s *Service) RemovePlanCondition(actor string, id int64) (int64, error) {
	var back int64
	err := s.db.Update(func(tx *store.Tx) error {
		v, err := s.planConds.Get(tx, id)
		if err != nil {
			return err
		}
		back = v.ProtocolID
		if _, err := s.draft(tx, back); err != nil {
			return err
		}
		if err := s.planConds.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "removed condition", "protocol", back, "months "+v.MonthsText())
	})
	return back, err
}

// ApproveProtocol makes a draft binding. The author cannot approve it. Older
// versions are retired; studies that run on them go on.
func (s *Service) ApproveProtocol(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.draft(tx, id)
		if err != nil {
			return err
		}
		if p.Author == actor {
			return fault.Invalid("", "You wrote this protocol. Another study manager must approve it.")
		}
		plan, err := s.plan(tx, id)
		if err != nil {
			return err
		}
		if len(plan.Tests) == 0 || len(plan.Conditions) == 0 {
			return fault.Invalid("", "A protocol needs at least one test and one condition.")
		}
		if plan.UnitsPerPull() == 0 {
			return fault.Invalid("", "The tests use no sample units. Enter how many units each test needs.")
		}
		for _, old := range s.protocols.List(tx, func(x Protocol) bool { return x.ID != id && same(x.Number, p.Number) && x.Status == ProtocolApproved }) {
			old.Status = ProtocolRetired
			if err := s.protocols.Update(tx, &old); err != nil {
				return err
			}
			if err := s.log.Add(tx, actor, "retired", "protocol", old.ID, "Replaced by "+p.Label()); err != nil {
				return err
			}
		}
		p.Status, p.ApprovedBy, p.ApprovedAt = ProtocolApproved, actor, time.Now().UTC()
		if err := s.protocols.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "approved", "protocol", id, p.Label())
	})
}

// RetireProtocol stops new studies on a protocol.
func (s *Service) RetireProtocol(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.protocols.Get(tx, id)
		if err != nil {
			return err
		}
		if p.Status == ProtocolRetired {
			return fault.Invalid("", "%s is already retired.", p.Label())
		}
		p.Status = ProtocolRetired
		if err := s.protocols.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "retired", "protocol", id, p.Label())
	})
}

// NewVersion copies a protocol into a new draft.
func (s *Service) NewVersion(actor string, id int64) (int64, error) {
	var newID int64
	err := s.db.Update(func(tx *store.Tx) error {
		plan, err := s.plan(tx, id)
		if err != nil {
			return err
		}
		p := plan.Protocol
		top := 0
		for _, x := range s.protocols.List(tx, func(x Protocol) bool { return same(x.Number, p.Number) }) {
			if x.Status == ProtocolDraft {
				return fault.Invalid("", "%s is still a draft. Finish it first.", x.Label())
			}
			top = max(top, x.Version)
		}
		p.Version, p.Status, p.Author, p.ApprovedBy, p.ApprovedAt = top+1, ProtocolDraft, actor, "", time.Time{}
		if err := s.protocols.Insert(tx, &p); err != nil {
			return err
		}
		newID = p.ID
		for _, t := range plan.Tests {
			t.Line.ProtocolID = newID
			if err := s.planTests.Insert(tx, &t.Line); err != nil {
				return err
			}
		}
		for _, c := range plan.Conditions {
			c.Line.ProtocolID = newID
			if err := s.planConds.Insert(tx, &c.Line); err != nil {
				return err
			}
		}
		return s.log.Add(tx, actor, "created", "protocol", newID, fmt.Sprintf("%s, copied from version %d", p.Label(), plan.Protocol.Version))
	})
	return newID, err
}
