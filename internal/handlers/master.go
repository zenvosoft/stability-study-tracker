package handlers

import (
	"fmt"
	"time"

	"zenvosoft.com/stability-study-tracker/internal/domain"
	"zenvosoft.com/stability-study-tracker/internal/platform/audit"
	"zenvosoft.com/stability-study-tracker/internal/platform/auth"
	"zenvosoft.com/stability-study-tracker/internal/platform/store"
	"zenvosoft.com/stability-study-tracker/internal/platform/web"
)

func (h *handler) registerMaster(app *web.App) {
	app.Page("GET /chambers", auth.Viewer, h.chamberList)
	app.Page("GET /chambers/new", auth.Supervisor, h.chamberForm)
	app.Page("POST /chambers/new", auth.Supervisor, h.chamberSave)
	app.Page("GET /chambers/{id}", auth.Viewer, h.chamberShow)
	app.Page("GET /chambers/{id}/edit", auth.Supervisor, h.chamberForm)
	app.Page("POST /chambers/{id}/edit", auth.Supervisor, h.chamberSave)
	app.Page("GET /chambers/{id}/readings", auth.Operator, h.readingsForm)
	app.Page("POST /chambers/{id}/readings", auth.Operator, h.readingsSave)
	app.Page("GET /chambers/{id}/excursion", auth.Operator, h.excursionForm)
	app.Page("POST /chambers/{id}/excursion", auth.Operator, h.excursionSave)
	app.Page("POST /excursions/{id}/assess", auth.Supervisor, h.assess)

	app.Page("GET /protocols", auth.Viewer, h.protocolList)
	app.Page("GET /protocols/new", auth.Supervisor, h.protocolForm)
	app.Page("POST /protocols/new", auth.Supervisor, h.protocolSave)
	app.Page("GET /protocols/{id}", auth.Viewer, h.protocolShow)
	app.Page("GET /protocols/{id}/edit", auth.Supervisor, h.protocolForm)
	app.Page("POST /protocols/{id}/edit", auth.Supervisor, h.protocolSave)
	app.Page("POST /protocols/{id}/tests", auth.Supervisor, h.planTestAdd)
	app.Page("POST /protocols/{id}/conditions", auth.Supervisor, h.planConditionAdd)
	app.Page("POST /protocol-tests/{id}/remove", auth.Supervisor, h.planTestRemove)
	app.Page("POST /protocol-conditions/{id}/remove", auth.Supervisor, h.planConditionRemove)
	app.Page("POST /protocols/{id}/approve", auth.Supervisor, h.approve)
	app.Page("POST /protocols/{id}/retire", auth.Supervisor, h.retire)
	app.Page("POST /protocols/{id}/new-version", auth.Supervisor, h.newVersion)

	app.Page("GET /setup-data", auth.Supervisor, h.masters)
	app.Page("GET /products/new", auth.Supervisor, h.productForm)
	app.Page("POST /products/new", auth.Supervisor, h.productSave)
	app.Page("GET /products/{id}/edit", auth.Supervisor, h.productForm)
	app.Page("POST /products/{id}/edit", auth.Supervisor, h.productSave)
	app.Page("GET /conditions/new", auth.Supervisor, h.conditionForm)
	app.Page("POST /conditions/new", auth.Supervisor, h.conditionSave)
	app.Page("GET /conditions/{id}/edit", auth.Supervisor, h.conditionForm)
	app.Page("POST /conditions/{id}/edit", auth.Supervisor, h.conditionSave)
	app.Page("GET /tests/new", auth.Supervisor, h.testForm)
	app.Page("POST /tests/new", auth.Supervisor, h.testSave)
	app.Page("GET /tests/{id}/edit", auth.Supervisor, h.testForm)
	app.Page("POST /tests/{id}/edit", auth.Supervisor, h.testSave)
	app.Page("GET /rules", auth.Supervisor, h.rules)
	app.Page("POST /rules", auth.Supervisor, h.rulesSave)
}

// editForm is the data of the simple add and edit pages.
type editForm struct {
	F       *web.Form
	New     bool
	Back    string
	Fixed   string // what cannot be changed on an edit page
	Started bool
	Options map[string][]web.Option
}

// editID returns the record ID of an edit page, or 0 on an add page.
func editID(c *web.Ctx) (int64, error) {
	if c.R.PathValue("id") == "" {
		return 0, nil
	}
	return c.PathID()
}

// finish saves a simple form: it redirects on success and shows the page again
// with the message when the input was refused.
func finish(c *web.Ctx, d editForm, page, title string, save func() (string, error)) error {
	if d.F.OK() {
		path, err := save()
		if err == nil {
			return c.Redirect(path, "ok", title+" saved.")
		}
		if !d.F.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid(page, title, d)
}

func (h *handler) masterOptions() (map[string][]web.Option, domain.Masters, error) {
	m, err := h.svc.Masters()
	out := map[string][]web.Option{"kinds": options(domain.ConditionKinds...)}
	for _, x := range m.Conditions {
		if x.Active {
			out["conditions"] = append(out["conditions"], web.Option{Value: web.IDString(x.ID), Label: x.Code + " (" + x.Text() + ")"})
		}
	}
	for _, x := range m.Tests {
		if x.Active {
			out["tests"] = append(out["tests"], web.Option{Value: web.IDString(x.ID), Label: x.Code + " " + x.Name})
		}
	}
	for _, x := range m.Products {
		if x.Active {
			out["products"] = append(out["products"], web.Option{Value: web.IDString(x.ID), Label: x.Label() + ", " + x.Pack})
		}
	}
	return out, m, err
}

// Chambers

func (h *handler) chamberList(c *web.Ctx) error {
	rows, err := h.svc.Chambers()
	if err != nil {
		return err
	}
	return c.Render("chambers", "Chambers", rows)
}

type chamberData struct {
	domain.ChamberView
	F *web.Form
}

func (h *handler) chamberShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Chamber(id)
	if err != nil {
		return err
	}
	return c.Render("chamber", "Chamber "+v.Chamber.Code, chamberData{v, web.NewForm(nil)})
}

func (h *handler) chamberForm(c *web.Ctx) error {
	id, err := editID(c)
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"active": "on"})
	d := editForm{F: f, New: id == 0, Back: "/chambers"}
	if id != 0 {
		v, err := h.svc.Chamber(id)
		if err != nil {
			return err
		}
		x := v.Chamber
		d.F = web.NewForm(map[string]string{"code": x.Code, "location": x.Location, "condition_id": web.IDString(x.ConditionID), "check_due": web.FormatDate(x.CheckDue), "active": web.Checked(x.Active)})
		d.Back = fmt.Sprintf("/chambers/%d", id)
	}
	if d.Options, _, err = h.masterOptions(); err != nil {
		return err
	}
	return c.Render("chamber_form", "Chamber", d)
}

func (h *handler) chamberSave(c *web.Ctx) error {
	id, err := editID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.Chamber{Code: f.Text("code", "Code", 30, true), Location: f.Text("location", "Location", 100, true), ConditionID: f.ID("condition_id", "Condition", true),
		CheckDue: f.Date("check_due", "Next calibration", false), Active: f.Bool("active")}
	v.ID = id
	d := editForm{F: f, New: id == 0, Back: "/chambers"}
	if d.Options, _, err = h.masterOptions(); err != nil {
		return err
	}
	return finish(c, d, "chamber_form", "Chamber", func() (string, error) {
		saved, err := h.svc.SaveChamber(c.Actor(), v)
		return fmt.Sprintf("/chambers/%d", saved), err
	})
}

func (h *handler) chamberEntry(c *web.Ctx, f *web.Form) (editForm, error) {
	id, err := c.PathID()
	if err != nil {
		return editForm{}, err
	}
	v, err := h.svc.Chamber(id)
	if err != nil {
		return editForm{}, err
	}
	return editForm{F: f, Back: fmt.Sprintf("/chambers/%d", id), Fixed: v.Chamber.Code + ", " + v.Condition.Text()}, nil
}

func (h *handler) readingsForm(c *web.Ctx) error {
	d, err := h.chamberEntry(c, web.NewForm(map[string]string{"at": web.FormatDateTime(time.Now())}))
	if err != nil {
		return err
	}
	return c.Render("readings", "Add readings", d)
}

func (h *handler) readingsSave(c *web.Ctx) error {
	f := c.Form()
	d, err := h.chamberEntry(c, f)
	if err != nil {
		return err
	}
	id, _ := c.PathID()
	var list []domain.Reading
	raw := []byte(f.Values.Get("data"))
	if up, err := c.Upload("file"); err == nil && len(up) > 0 {
		raw = up
	}
	if len(raw) > 0 {
		if list, err = domain.ParseReadings(raw); err != nil && !f.Absorb(err) {
			return err
		}
	} else {
		r := domain.Reading{At: f.DateTime("at", "Time", true), Temp: f.Float("temp", "Temperature", -200, 200, true), RH: f.Float("rh", "Humidity", 0, 100, false)}
		list = []domain.Reading{r}
	}
	if f.OK() {
		res, err := h.svc.AddReadings(c.Actor(), id, list)
		if err == nil {
			return c.Redirect(d.Back, "ok", res.Text())
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("readings", "Add readings", d)
}

func (h *handler) excursionForm(c *web.Ctx) error {
	d, err := h.chamberEntry(c, web.NewForm(nil))
	if err != nil {
		return err
	}
	return c.Render("excursion_form", "Record excursion", d)
}

func (h *handler) excursionSave(c *web.Ctx) error {
	f := c.Form()
	d, err := h.chamberEntry(c, f)
	if err != nil {
		return err
	}
	id, _ := c.PathID()
	v := domain.Excursion{ChamberID: id, StartAt: f.DateTime("start_at", "Start", true), EndAt: f.DateTime("end_at", "End", true)}
	v.MinTemp, v.MaxTemp = f.Float("min_temp", "Lowest temperature", -200, 200, true), f.Float("max_temp", "Highest temperature", -200, 200, true)
	v.MinRH, v.MaxRH = f.Float("min_rh", "Lowest humidity", 0, 100, false), f.Float("max_rh", "Highest humidity", 0, 100, false)
	return finish(c, d, "excursion_form", "Excursion", func() (string, error) { return d.Back, h.svc.AddExcursion(c.Actor(), v) })
}

func (h *handler) assess(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	e, err := h.svc.Excursion(id)
	if err != nil {
		return err
	}
	f := c.Form()
	impact := f.Choice("impact", "Impact", options(domain.ImpactNone, domain.ImpactAffected), true)
	text := f.Text("text", "Reason", 2000, true)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.Assess(c.Actor(), id, impact, text); err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/chambers/%d", e.ChamberID), "ok", "Assessment saved.")
}

// Protocols

func (h *handler) protocolList(c *web.Ctx) error {
	q, status := c.Query("q"), c.Query("status")
	rows, err := h.svc.Protocols(q, status)
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, rows, 50)
	return c.Render("protocols", "Protocols", struct {
		Q, Status string
		States    []web.Option
		Rows      []domain.ProtocolRow
		Pager     web.Pager
	}{q, status, options(domain.ProtocolDraft, domain.ProtocolApproved, domain.ProtocolRetired), items, pager})
}

func (h *handler) protocolForm(c *web.Ctx) error {
	id, err := editID(c)
	if err != nil {
		return err
	}
	d := editForm{F: web.NewForm(map[string]string{"before": "3", "after": "7", "test_days": "30"}), New: id == 0, Back: "/protocols"}
	if id != 0 {
		p, _, err := h.svc.Protocol(id)
		if err != nil {
			return err
		}
		v := p.Protocol
		d.F = web.NewForm(map[string]string{"number": v.Number, "title": v.Title, "product_id": web.IDString(v.ProductID), "before": fmt.Sprint(v.Before), "after": fmt.Sprint(v.After), "test_days": fmt.Sprint(v.TestDays)})
		d.Back = protocolPath(id)
	}
	if d.Options, _, err = h.masterOptions(); err != nil {
		return err
	}
	return c.Render("protocol_form", "Protocol", d)
}

func protocolPath(id int64) string { return fmt.Sprintf("/protocols/%d", id) }

func (h *handler) protocolSave(c *web.Ctx) error {
	id, err := editID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.Protocol{Number: f.Text("number", "Number", 40, true), Title: f.Text("title", "Title", 200, true), ProductID: f.ID("product_id", "Product", true),
		Before: int(f.Int("before", "Days early", 0, 60, true)), After: int(f.Int("after", "Days late", 0, 60, true)), TestDays: int(f.Int("test_days", "Days for testing", 1, 365, true))}
	v.ID = id
	d := editForm{F: f, New: id == 0, Back: "/protocols"}
	if d.Options, _, err = h.masterOptions(); err != nil {
		return err
	}
	return finish(c, d, "protocol_form", "Protocol", func() (string, error) {
		saved, err := h.svc.SaveProtocol(c.Actor(), v)
		return protocolPath(saved), err
	})
}

type protocolData struct {
	domain.Plan
	History []audit.Entry
	F       *web.Form
	Options map[string][]web.Option
}

func (h *handler) protocolPage(c *web.Ctx, f *web.Form) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, hist, err := h.svc.Protocol(id)
	if err != nil {
		return err
	}
	o, _, err := h.masterOptions()
	if err != nil {
		return err
	}
	d := protocolData{p, hist, f, o}
	if !f.OK() {
		return c.RenderInvalid("protocol", p.Protocol.Label(), d)
	}
	return c.Render("protocol", p.Protocol.Label(), d)
}

func (h *handler) protocolShow(c *web.Ctx) error {
	return h.protocolPage(c, web.NewForm(map[string]string{"units": "1"}))
}

func (h *handler) planTestAdd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.ProtocolTest{ProtocolID: id, TestID: f.ID("test_id", "Test", true), HasLow: f.Get("low") != "", Low: f.Float("low", "Lower limit", -1e12, 1e12, false),
		HasHigh: f.Get("high") != "", High: f.Float("high", "Upper limit", -1e12, 1e12, false), Units: int(f.Int("units", "Units per pull", 0, 10000, true)),
		BigChange: f.Float("big_change", "Significant change", 0, 1000, false)}
	if f.OK() {
		err := h.svc.AddPlanTest(c.Actor(), v)
		if err == nil {
			return c.Redirect(protocolPath(id), "ok", "Test added.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.protocolPage(c, f)
}

func (h *handler) planConditionAdd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.ProtocolCondition{ProtocolID: id, ConditionID: f.ID("condition_id", "Condition", true)}
	if v.Months, err = domain.ParseMonths(f.Text("months", "Months", 200, true)); err != nil && !f.Absorb(err) {
		return err
	}
	if f.OK() {
		err := h.svc.AddPlanCondition(c.Actor(), v)
		if err == nil {
			return c.Redirect(protocolPath(id), "ok", "Condition added.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.protocolPage(c, f)
}

// planAction runs a protocol button and returns to the protocol page.
func planAction(c *web.Ctx, done string, fn func(actor string, id int64) (int64, error)) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	back, err := fn(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(protocolPath(back), "ok", done)
}

func (h *handler) planTestRemove(c *web.Ctx) error {
	return planAction(c, "Test removed.", h.svc.RemovePlanTest)
}

func (h *handler) planConditionRemove(c *web.Ctx) error {
	return planAction(c, "Condition removed.", h.svc.RemovePlanCondition)
}

func (h *handler) approve(c *web.Ctx) error {
	return planAction(c, "Protocol approved. Studies can use it now.", func(a string, id int64) (int64, error) { return id, h.svc.ApproveProtocol(a, id) })
}

func (h *handler) retire(c *web.Ctx) error {
	return planAction(c, "Protocol retired. Running studies go on.", func(a string, id int64) (int64, error) { return id, h.svc.RetireProtocol(a, id) })
}

func (h *handler) newVersion(c *web.Ctx) error {
	return planAction(c, "New version created as a draft.", h.svc.NewVersion)
}

// Master data

func (h *handler) masters(c *web.Ctx) error {
	_, m, err := h.masterOptions()
	if err != nil {
		return err
	}
	return c.Render("masters", "Master data", m)
}

// pick finds a record of the master data for an edit page.
func pick[T any](list []T, id int64, get func(T) int64) (T, error) {
	for _, x := range list {
		if get(x) == id {
			return x, nil
		}
	}
	var none T
	return none, store.ErrNotFound
}

func (h *handler) productForm(c *web.Ctx) error {
	id, err := editID(c)
	if err != nil {
		return err
	}
	d := editForm{F: web.NewForm(map[string]string{"active": "on"}), New: id == 0, Back: "/setup-data"}
	if id != 0 {
		m, err := h.svc.Masters()
		if err != nil {
			return err
		}
		v, err := pick(m.Products, id, func(x domain.Product) int64 { return x.ID })
		if err != nil {
			return err
		}
		d.F = web.NewForm(map[string]string{"code": v.Code, "name": v.Name, "pack": v.Pack, "claim_months": fmt.Sprint(v.ClaimMonths), "active": web.Checked(v.Active)})
	}
	return c.Render("product_form", "Product", d)
}

func (h *handler) productSave(c *web.Ctx) error {
	id, err := editID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.Product{Code: f.Text("code", "Code", 40, true), Name: f.Text("name", "Name", 100, true), Pack: f.Text("pack", "Pack", 100, true),
		ClaimMonths: int(f.Int("claim_months", "Shelf life", 0, domain.MaxMonths, false)), Active: f.Bool("active")}
	v.ID = id
	return finish(c, editForm{F: f, New: id == 0, Back: "/setup-data"}, "product_form", "Product", func() (string, error) { return "/setup-data", h.svc.SaveProduct(c.Actor(), v) })
}

func (h *handler) conditionForm(c *web.Ctx) error {
	id, err := editID(c)
	if err != nil {
		return err
	}
	d := editForm{F: web.NewForm(map[string]string{"active": "on", "humid": "on", "temp_tol": "2", "rh_tol": "5"}), New: id == 0, Back: "/setup-data"}
	var m domain.Masters
	if d.Options, m, err = h.masterOptions(); err != nil {
		return err
	}
	if id != 0 {
		v, err := pick(m.Conditions, id, func(x domain.Condition) int64 { return x.ID })
		if err != nil {
			return err
		}
		d.F = web.NewForm(map[string]string{"code": v.Code, "kind": v.Kind, "temp": web.FormatFloat(v.Temp), "temp_tol": web.FormatFloat(v.TempTol), "humid": web.Checked(v.Humid),
			"rh": web.FormatFloat(v.RH), "rh_tol": web.FormatFloat(v.RHTol), "active": web.Checked(v.Active)})
	}
	return c.Render("condition_form", "Condition", d)
}

func (h *handler) conditionSave(c *web.Ctx) error {
	id, err := editID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.Condition{Code: f.Text("code", "Code", 30, true), Kind: f.Choice("kind", "Kind", options(domain.ConditionKinds...), true), Temp: f.Float("temp", "Temperature", -196, 200, true),
		TempTol: f.Float("temp_tol", "Temperature tolerance", 0.1, 50, true), Humid: f.Bool("humid"), RH: f.Float("rh", "Humidity", 0, 100, false), RHTol: f.Float("rh_tol", "Humidity tolerance", 0, 50, false), Active: f.Bool("active")}
	v.ID = id
	d := editForm{F: f, New: id == 0, Back: "/setup-data"}
	if d.Options, _, err = h.masterOptions(); err != nil {
		return err
	}
	return finish(c, d, "condition_form", "Condition", func() (string, error) { return "/setup-data", h.svc.SaveCondition(c.Actor(), v) })
}

func (h *handler) testForm(c *web.Ctx) error {
	id, err := editID(c)
	if err != nil {
		return err
	}
	d := editForm{F: web.NewForm(map[string]string{"active": "on", "numeric": "on", "decimals": "1"}), New: id == 0, Back: "/setup-data"}
	if id != 0 {
		m, err := h.svc.Masters()
		if err != nil {
			return err
		}
		v, err := pick(m.Tests, id, func(x domain.Test) int64 { return x.ID })
		if err != nil {
			return err
		}
		d.F = web.NewForm(map[string]string{"code": v.Code, "name": v.Name, "unit": v.Unit, "decimals": fmt.Sprint(v.Decimals), "numeric": web.Checked(v.Numeric), "active": web.Checked(v.Active)})
	}
	return c.Render("test_form", "Test", d)
}

func (h *handler) testSave(c *web.Ctx) error {
	id, err := editID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.Test{Code: f.Text("code", "Code", 30, true), Name: f.Text("name", "Name", 100, true), Unit: f.Text("unit", "Unit", 20, false),
		Decimals: int(f.Int("decimals", "Decimals", 0, 6, false)), Numeric: f.Bool("numeric"), Active: f.Bool("active")}
	v.ID = id
	return finish(c, editForm{F: f, New: id == 0, Back: "/setup-data"}, "test_form", "Test", func() (string, error) { return "/setup-data", h.svc.SaveTest(c.Actor(), v) })
}

func (h *handler) rules(c *web.Ctx) error {
	v, err := h.svc.Settings()
	if err != nil {
		return err
	}
	return c.Render("rules", "Site rules", editForm{Back: "/setup-data", F: web.NewForm(map[string]string{"company": v.Company, "grace_minutes": fmt.Sprint(v.GraceMinutes), "stale_hours": web.FormatFloat(v.StaleHours),
		"extra_factor": web.FormatFloat(v.ExtraFactor), "extra_months": fmt.Sprint(v.ExtraMonths), "pooling_level": web.FormatFloat(v.PoolingLevel), "outlier_chance": web.FormatFloat(v.OutlierChance)})})
}

func (h *handler) rulesSave(c *web.Ctx) error {
	f := c.Form()
	v := domain.Settings{Company: f.Text("company", "Company", 120, true), GraceMinutes: int(f.Int("grace_minutes", "Grace time", 0, 1440, true)), StaleHours: f.Float("stale_hours", "Time without a reading", 0.1, 720, true),
		ExtraFactor: f.Float("extra_factor", "Factor", 1, 3, true), ExtraMonths: int(f.Int("extra_months", "Extra months", 0, 36, true)),
		PoolingLevel: f.Float("pooling_level", "Pooling level", 0.01, 0.5, true), OutlierChance: f.Float("outlier_chance", "Prediction interval", 80, 99.9, true)}
	return finish(c, editForm{F: f, Back: "/setup-data"}, "rules", "Site rules", func() (string, error) { return "/setup-data", h.svc.SaveSettings(c.Actor(), v) })
}
