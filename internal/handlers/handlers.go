// Package handlers connects HTTP routes to the stability service.
package handlers

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/stability-study-tracker/internal/domain"
	"zenvosoft.com/stability-study-tracker/internal/platform/auth"
	"zenvosoft.com/stability-study-tracker/internal/platform/fault"
	"zenvosoft.com/stability-study-tracker/internal/platform/web"
)

type handler struct{ svc *domain.Service }

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	h := &handler{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, h.dashboard)
	app.Page("GET /schedule", auth.Viewer, h.schedule)
	app.Page("GET /schedule.csv", auth.Viewer, h.scheduleCSV)

	app.Page("GET /studies", auth.Viewer, h.studyList)
	app.Page("GET /studies/new", auth.Supervisor, h.studyNew)
	app.Page("POST /studies/new", auth.Supervisor, h.studySave)
	app.Page("GET /studies/{id}", auth.Viewer, h.studyShow("study"))
	app.Page("GET /studies/{id}/report", auth.Viewer, h.studyShow("study_report"))
	app.Page("GET /studies/{id}/labels", auth.Viewer, h.studyShow("study_labels"))
	app.Page("GET /studies/{id}/results.csv", auth.Viewer, h.studyCSV)
	app.Page("GET /studies/{id}/edit", auth.Supervisor, h.studyEdit)
	app.Page("POST /studies/{id}/edit", auth.Supervisor, h.studySave)
	app.Page("POST /studies/{id}/place", auth.Supervisor, h.place)
	app.Page("POST /studies/{id}/start", auth.Supervisor, h.start)
	app.Page("POST /studies/{id}/complete", auth.Supervisor, h.end(false))
	app.Page("POST /studies/{id}/stop", auth.Supervisor, h.end(true))
	app.Page("POST /placements/{id}/withdraw", auth.Operator, h.withdraw)
	app.Page("POST /placements/{id}/move", auth.Operator, h.move)

	app.Page("GET /pulls/{id}", auth.Viewer, h.pullShow)
	app.Page("POST /pulls/{id}/pull", auth.Operator, h.pull)
	app.Page("POST /pulls/{id}/results", auth.Operator, h.results)
	app.Page("POST /pulls/{id}/review", auth.Operator, h.reviewPull)
	app.Page("POST /pulls/{id}/skip", auth.Supervisor, h.skip)
	app.Page("POST /pulls/{id}/set-back", auth.Supervisor, h.undo)
	app.Page("GET /review", auth.Operator, h.reviewList)
	app.Page("POST /results/{id}/review", auth.Operator, h.review)
	app.Page("POST /results/{id}/finding", auth.Supervisor, h.finding)
	app.Page("POST /results/{id}/reopen", auth.Supervisor, h.reopen)

	app.Page("GET /trend", auth.Viewer, h.trend)
	app.Page("GET /analysis", auth.Viewer, h.analysisList)
	app.Page("GET /analysis/show", auth.Viewer, h.analysis)
	app.Page("GET /reports", auth.Viewer, h.reports)
	app.Page("GET /reports.csv", auth.Viewer, h.reportsCSV)

	h.registerMaster(app)
	h.registerAPI(app)
}

// formFault turns the errors of a small form into one message, for buttons
// that have no page of their own to redisplay.
func formFault(f *web.Form) error {
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func options(values ...string) []web.Option {
	out := make([]web.Option, 0, len(values))
	for _, v := range values {
		out = append(out, web.Option{Value: v, Label: strings.ToUpper(v[:1]) + v[1:]})
	}
	return out
}

func studyPath(id int64) string { return fmt.Sprintf("/studies/%d", id) }
func pullPath(id int64) string  { return fmt.Sprintf("/pulls/%d", id) }

func (h *handler) dashboard(c *web.Ctx) error {
	d, err := h.svc.Dashboard()
	if err != nil {
		return err
	}
	return c.Render("dashboard", "Dashboard", d)
}

// period reads from and to dates. The end date is included, so the returned
// end is the start of the next day.
func period(c *web.Ctx, first, last time.Time) (from, to time.Time, f *web.Form) {
	f = web.NewForm(map[string]string{"from": c.Query("from"), "to": c.Query("to")})
	if f.Get("from") == "" {
		f.Values.Set("from", web.FormatDate(first))
	}
	if f.Get("to") == "" {
		f.Values.Set("to", web.FormatDate(last))
	}
	from, to = f.Date("from", "From", true), f.Date("to", "To", true)
	if f.OK() && to.Before(from) {
		f.Fail("to", "The end date is before the start date.")
	}
	return from, to.AddDate(0, 0, 1), f
}

func query(f *web.Form) string {
	return url.Values{"from": {f.Get("from")}, "to": {f.Get("to")}}.Encode()
}

func (h *handler) schedule(c *web.Ctx) error {
	now := time.Now()
	from, to, f := period(c, now, now.AddDate(0, 3, 0))
	d := struct {
		F      *web.Form
		Rows   []domain.PullRow
		Load   []web.Point
		Export string
	}{F: f, Export: "/schedule.csv?" + query(f)}
	if !f.OK() {
		return c.RenderInvalid("schedule", "Schedule", d)
	}
	var err error
	if d.Rows, err = h.svc.Schedule(from, to); err != nil {
		return err
	}
	load, err := h.svc.Workload(12)
	if err != nil {
		return err
	}
	for _, l := range load {
		d.Load = append(d.Load, web.Point{Label: l.Month.Format("Jan 2006"), Value: float64(l.Units), Text: fmt.Sprintf("%d pulls, %d units", l.Pulls, l.Units)})
	}
	return c.Render("schedule", "Schedule", d)
}

func (h *handler) scheduleCSV(c *web.Ctx) error {
	now := time.Now()
	from, to, f := period(c, now, now.AddDate(0, 3, 0))
	if !f.OK() {
		return formFault(f)
	}
	list, err := h.svc.Schedule(from, to)
	if err != nil {
		return err
	}
	var rows [][]string
	for _, r := range list {
		rows = append(rows, []string{r.Study.Number, r.Product.Label(), r.Study.Batch, r.Where(), r.Chamber.Code, r.Placement.Position, fmt.Sprint(r.Pull.Month),
			web.FormatDate(r.Pull.DueOn), web.FormatDate(r.Pull.FromDay), web.FormatDate(r.Pull.ToDay), fmt.Sprint(r.Units), r.State()})
	}
	return c.CSV("schedule.csv", []string{"Study", "Product", "Batch", "Condition", "Chamber", "Position", "Month", "Due", "Window from", "Window to", "Units", "State"}, rows)
}

// Studies

func (h *handler) studyList(c *web.Ctx) error {
	q, status := c.Query("q"), c.Query("status")
	rows, err := h.svc.Studies(q, status)
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, rows, 50)
	return c.Render("studies", "Studies", struct {
		Q, Status string
		States    []web.Option
		Rows      []domain.StudyRow
		Pager     web.Pager
	}{q, status, options(domain.StudyDraft, domain.StudyRunning, domain.StudyCompleted, domain.StudyStopped), items, pager})
}

func (h *handler) studyForm(f *web.Form, id int64) (editForm, error) {
	d := editForm{F: f, New: id == 0, Back: "/studies", Options: map[string][]web.Option{"purposes": options(domain.Purposes...)}}
	if id != 0 {
		v, err := h.svc.Study(id)
		if err != nil {
			return d, err
		}
		d.Back = studyPath(id)
		d.Fixed = fmt.Sprintf("%s, %s, protocol %s", v.Study.Number, v.Product.Label(), v.Protocol.Label())
		d.Started = v.Study.Status != domain.StudyDraft
		return d, nil
	}
	list, err := h.svc.Protocols("", domain.ProtocolApproved)
	if err != nil {
		return d, err
	}
	var o []web.Option
	for _, p := range list {
		o = append(o, web.Option{Value: web.IDString(p.Protocol.ID), Label: p.Protocol.Label() + ", " + p.Product.Label()})
	}
	d.Options["protocols"] = o
	return d, nil
}

func (h *handler) studyNew(c *web.Ctx) error {
	d, err := h.studyForm(web.NewForm(map[string]string{"start_on": web.FormatDate(time.Now()), "protocol_id": c.Query("protocol")}), 0)
	if err != nil {
		return err
	}
	return c.Render("study_form", "New study", d)
}

func (h *handler) studyEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Study(id)
	if err != nil {
		return err
	}
	st := v.Study
	d, err := h.studyForm(web.NewForm(map[string]string{"batch": st.Batch, "made_on": web.FormatDate(st.MadeOn), "start_on": web.FormatDate(st.StartOn), "purpose": st.Purpose, "conclusion": st.Conclusion}), id)
	if err != nil {
		return err
	}
	return c.Render("study_form", "Edit study", d)
}

func (h *handler) studySave(c *web.Ctx) error {
	id, err := editID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	d, err := h.studyForm(f, id)
	if err != nil {
		return err
	}
	v := domain.Study{Purpose: f.Choice("purpose", "Purpose", options(domain.Purposes...), true)}
	v.ID = id
	if d.Started {
		v.Conclusion = f.Text("conclusion", "Conclusion", 4000, false)
	} else {
		v.Batch, v.MadeOn, v.StartOn = f.Text("batch", "Batch", 60, true), f.Date("made_on", "Made on", true), f.Date("start_on", "Start", true)
		if id == 0 {
			v.ProtocolID = f.ID("protocol_id", "Protocol", true)
		}
	}
	if f.OK() {
		saved, err := h.svc.SaveStudy(c.Actor(), v)
		if err == nil {
			return c.Redirect(studyPath(saved), "ok", "Study saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("study_form", "Study", d)
}

type studyData struct {
	domain.StudyView
	F        *web.Form
	Chambers map[int64][]web.Option // by condition
}

func (h *handler) studyShow(page string) web.Handler {
	return func(c *web.Ctx) error {
		id, err := c.PathID()
		if err != nil {
			return err
		}
		v, err := h.svc.Study(id)
		if err != nil {
			return err
		}
		chambers, err := h.svc.Chambers()
		if err != nil {
			return err
		}
		d := studyData{v, web.NewForm(nil), map[int64][]web.Option{}}
		for _, x := range chambers {
			if x.Chamber.Active {
				d.Chambers[x.Condition.ID] = append(d.Chambers[x.Condition.ID], web.Option{Value: web.IDString(x.Chamber.ID), Label: x.Chamber.Code + ", " + x.Chamber.Location})
			}
		}
		return c.Render(page, "Study "+v.Study.Number, d)
	}
}

func (h *handler) studyCSV(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Study(id)
	if err != nil {
		return err
	}
	var rows [][]string
	for _, m := range v.Matrices {
		for _, r := range m.Rows {
			for i, x := range r.Cells {
				if !x.Has {
					continue
				}
				single := make([]string, len(x.Result.Values))
				for j, s := range x.Result.Values {
					single[j] = web.FormatFloat(s)
				}
				state := "inside"
				if x.Result.Outside {
					state = "outside"
				}
				rows = append(rows, []string{v.Study.Number, v.Product.Code, v.Study.Batch, m.Condition.Code, fmt.Sprint(m.Months[i]), r.Test.Test.Code, x.Text, r.Test.Test.Unit,
					strings.Join(single, " "), r.Test.Line.Limits(), state, x.Result.Remark, x.Result.EnteredBy, x.Result.ReviewedBy})
			}
		}
	}
	return c.CSV(v.Study.Number+".csv", []string{"Study", "Product", "Batch", "Condition", "Month", "Test", "Result", "Unit", "Single values", "Limits", "State", "Remark", "Entered by", "Reviewed by"}, rows)
}

func (h *handler) place(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.Placement{StudyID: id, ConditionID: f.ID("condition_id", "Condition", true), ChamberID: f.ID("chamber_id", "Chamber", true),
		Units: int(f.Int("units", "Units", 1, 1e6, true)), Position: f.Text("position", "Position", 60, false)}
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.Place(c.Actor(), v); err != nil {
		return err
	}
	return c.Redirect(studyPath(id), "ok", "Storage place saved.")
}

func (h *handler) start(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.svc.StartStudy(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect(studyPath(id), "ok", "Study started. All time points are planned.")
}

func (h *handler) end(stop bool) web.Handler {
	return func(c *web.Ctx) error {
		id, err := c.PathID()
		if err != nil {
			return err
		}
		f := c.Form()
		text := f.Text("conclusion", "Conclusion", 4000, true)
		if !f.OK() {
			return formFault(f)
		}
		if err := h.svc.EndStudy(c.Actor(), id, stop, text); err != nil {
			return err
		}
		return c.Redirect(studyPath(id), "ok", "Study closed.")
	}
}

func (h *handler) withdraw(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.Withdrawal{PlacementID: id, Units: int(f.Int("units", "Units", 1, 1e6, true)), Reason: f.Text("reason", "Reason", 300, true), By: c.Actor()}
	if !f.OK() {
		return formFault(f)
	}
	study, err := h.svc.Withdraw(v)
	if err != nil {
		return err
	}
	return c.Redirect(studyPath(study), "ok", "Samples taken out.")
}

func (h *handler) move(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	to, reason := f.ID("chamber_id", "Chamber", true), f.Text("reason", "Reason", 300, true)
	if !f.OK() {
		return formFault(f)
	}
	study, err := h.svc.Move(c.Actor(), id, to, reason)
	if err != nil {
		return err
	}
	return c.Redirect(studyPath(study), "ok", "Samples moved.")
}

// Time points

type pullData struct {
	domain.PullView
	F        *web.Form
	PassFail []web.Option
}

func (h *handler) pullPage(c *web.Ctx, id int64, f *web.Form) error {
	v, err := h.svc.Pull(id)
	if err != nil {
		return err
	}
	title := fmt.Sprintf("%s, month %d, %s", v.Study.Number, v.Pull.Month, v.Where())
	if !f.OK() {
		return c.RenderInvalid("pull", title, pullData{v, f, options("pass", "fail")})
	}
	if f.Get("units") == "" {
		f.Values.Set("units", fmt.Sprint(v.Units))
		f.Values.Set("pulled_on", web.FormatDate(time.Now()))
	}
	return c.Render("pull", title, pullData{v, f, options("pass", "fail")})
}

func (h *handler) pullShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return h.pullPage(c, id, web.NewForm(nil))
}

func (h *handler) pull(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	on, units := f.Date("pulled_on", "Pulled on", true), int(f.Int("units", "Units", 1, 1e6, true))
	remark := f.Text("remark", "Remark", 500, false)
	if f.OK() {
		err := h.svc.PullSamples(c.Actor(), id, on, units, remark)
		if err == nil {
			return c.Redirect(pullPath(id), "ok", "Pull recorded. Enter the results below.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.pullPage(c, id, f)
}

func (h *handler) results(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Pull(id)
	if err != nil {
		return err
	}
	f := c.Form()
	var list []domain.Entry
	for _, t := range v.Plan.Tests {
		n := web.IDString(t.Test.ID)
		list = append(list, domain.Entry{TestID: t.Test.ID, Raw: f.Text("v_"+n, t.Test.Name, 200, false), Remark: f.Text("r_"+n, "Remark", 300, false)})
	}
	if f.OK() {
		outside, err := h.svc.EnterResults(c.Actor(), id, list)
		if err == nil {
			text := "Results saved."
			if outside > 0 {
				text = fmt.Sprintf("Results saved. Outside the limits: %d. Inform the study manager and start an investigation.", outside)
			}
			return c.Redirect(pullPath(id), "ok", text)
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.pullPage(c, id, f)
}

func (h *handler) reviewPull(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	n, err := h.svc.ReviewPull(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(pullPath(id), "ok", fmt.Sprintf("Results reviewed: %d.", n))
}

// withReason runs an action that needs a written reason.
func withReason(fn func(actor string, id int64, reason string) (string, error), done string) web.Handler {
	return func(c *web.Ctx) error {
		id, err := c.PathID()
		if err != nil {
			return err
		}
		f := c.Form()
		reason := f.Text("reason", "Reason", 1000, true)
		if !f.OK() {
			return formFault(f)
		}
		path, err := fn(c.Actor(), id, reason)
		if err != nil {
			return err
		}
		return c.Redirect(path, "ok", done)
	}
}

func (h *handler) skip(c *web.Ctx) error {
	return withReason(func(actor string, id int64, reason string) (string, error) {
		return pullPath(id), h.svc.SkipPull(actor, id, reason)
	}, "Time point skipped.")(c)
}

func (h *handler) undo(c *web.Ctx) error {
	return withReason(func(actor string, id int64, reason string) (string, error) {
		return pullPath(id), h.svc.UndoPull(actor, id, reason)
	}, "Time point is planned again.")(c)
}

func (h *handler) reopen(c *web.Ctx) error {
	return withReason(func(actor string, id int64, reason string) (string, error) {
		pull, err := h.svc.ReopenResult(actor, id, reason)
		return pullPath(pull), err
	}, "Result reopened. It can be corrected and needs a new review.")(c)
}

func (h *handler) reviewList(c *web.Ctx) error {
	rows, err := h.svc.ReviewList()
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, rows, 50)
	return c.Render("review", "Results to review", struct {
		Rows  []domain.ResultRow
		Pager web.Pager
	}{items, pager})
}

func (h *handler) review(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	pull, err := h.svc.ReviewResult(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(pullPath(pull), "ok", "Result reviewed.")
}

func (h *handler) finding(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	outcome := f.Choice("finding", "Outcome", options(domain.FindingConfirmed, domain.FindingLabError), true)
	text := f.Text("text", "What the investigation found", 2000, true)
	if !f.OK() {
		return formFault(f)
	}
	pull, err := h.svc.DecideFinding(c.Actor(), id, outcome, text)
	if err != nil {
		return err
	}
	return c.Redirect(pullPath(pull), "ok", "Decision recorded.")
}

// Reports

type reportData struct {
	F      *web.Form
	R      domain.Report
	Export string
}

func (h *handler) reports(c *web.Ctx) error {
	now := time.Now()
	from, to, f := period(c, now.AddDate(-1, 0, 1), now)
	d := reportData{F: f, Export: "/reports.csv?" + query(f)}
	if !f.OK() {
		return c.RenderInvalid("reports", "Reports", d)
	}
	var err error
	if d.R, err = h.svc.Report(from, to); err != nil {
		return err
	}
	return c.Render("reports", "Reports", d)
}

func (h *handler) reportsCSV(c *web.Ctx) error {
	now := time.Now()
	from, to, f := period(c, now.AddDate(-1, 0, 1), now)
	if !f.OK() {
		return formFault(f)
	}
	v, err := h.svc.Report(from, to)
	if err != nil {
		return err
	}
	var rows [][]string
	for _, r := range v.Late {
		rows = append(rows, []string{r.Study.Number, r.Product.Label(), r.Study.Batch, r.Where(), fmt.Sprint(r.Pull.Month), web.FormatDate(r.Pull.DueOn), web.FormatDate(r.Pull.ToDay), web.FormatDate(r.Pull.PulledOn), r.Pull.Remark})
	}
	return c.CSV("late-pulls.csv", []string{"Study", "Product", "Batch", "Condition", "Month", "Due", "Window to", "Pulled on", "Remark"}, rows)
}
