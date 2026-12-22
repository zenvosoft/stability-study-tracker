package handlers

import (
	"net/http"
	"strconv"
	"time"

	"zenvosoft.com/stability-study-tracker/internal/domain"
	"zenvosoft.com/stability-study-tracker/internal/platform/auth"
	"zenvosoft.com/stability-study-tracker/internal/platform/fault"
	"zenvosoft.com/stability-study-tracker/internal/platform/web"
)

func (h *handler) registerAPI(app *web.App) {
	app.API("POST /api/v1/readings", auth.Operator, h.apiReadings)
	app.API("GET /api/v1/chambers", auth.Viewer, h.apiChambers)
	app.API("GET /api/v1/pulls", auth.Viewer, h.apiPulls)
	app.API("POST /api/v1/results", auth.Operator, h.apiResults)
	app.API("GET /api/v1/studies/{id}/results", auth.Viewer, h.apiStudy)
}

type obj = map[string]any

// apiReadings takes values from a data logger or a building control system.
func (h *handler) apiReadings(c *web.Ctx) error {
	var in struct {
		Chamber  string           `json:"chamber"`
		Readings []domain.Reading `json:"readings"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if len(in.Readings) == 0 {
		return fault.Invalid("", "Send at least one reading.")
	}
	for i := range in.Readings {
		if in.Readings[i].At.IsZero() {
			in.Readings[i].At = time.Now()
		}
	}
	ch, err := h.svc.ChamberByCode(in.Chamber)
	if err != nil {
		return err
	}
	res, err := h.svc.AddReadings(c.Actor(), ch.ID, in.Readings)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, res)
}

func (h *handler) apiChambers(c *web.Ctx) error {
	rows, err := h.svc.Chambers()
	if err != nil {
		return err
	}
	out := []obj{}
	for _, r := range rows {
		x := obj{"code": r.Chamber.Code, "condition": r.Condition.Code, "active": r.Chamber.Active, "outside": r.Outside, "no_reading": r.Stale, "studies": r.Studies, "unassessed_excursions": r.Open}
		if !r.Chamber.LastAt.IsZero() {
			x["last_at"], x["temp"], x["rh"] = r.Chamber.LastAt.UTC().Format(time.RFC3339), r.Chamber.LastTemp, r.Chamber.LastRH
		}
		out = append(out, x)
	}
	return c.JSON(http.StatusOK, obj{"chambers": out})
}

func (h *handler) apiPulls(c *web.Ctx) error {
	days := 30
	if v := c.Query("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 3660 {
			return fault.Invalid("", "days must be from 1 to 3660.")
		}
		days = n
	}
	now := time.Now()
	rows, err := h.svc.Schedule(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local), now.AddDate(0, 0, days))
	if err != nil {
		return err
	}
	out := []obj{}
	for _, r := range rows {
		out = append(out, obj{"id": r.Pull.ID, "study": r.Study.Number, "product": r.Product.Code, "batch": r.Study.Batch, "condition": r.Condition.Code, "chamber": r.Chamber.Code, "month": r.Pull.Month,
			"due": web.FormatDate(r.Pull.DueOn), "from": web.FormatDate(r.Pull.FromDay), "to": web.FormatDate(r.Pull.ToDay), "units": r.Units, "state": r.State()})
	}
	return c.JSON(http.StatusOK, obj{"pulls": out})
}

// apiResults takes results from a laboratory system. An empty condition means
// the initial test.
func (h *handler) apiResults(c *web.Ctx) error {
	var in struct {
		Study     string `json:"study"`
		Condition string `json:"condition"`
		Month     int    `json:"month"`
		Results   []struct {
			Test   string `json:"test"`
			Value  string `json:"value"`
			Remark string `json:"remark"`
		} `json:"results"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	pull, err := h.svc.FindPull(in.Study, in.Condition, in.Month)
	if err != nil {
		return err
	}
	var list []domain.Entry
	for _, r := range in.Results {
		id := int64(0)
		for _, t := range pull.Plan.Tests {
			if t.Test.Code == r.Test {
				id = t.Test.ID
			}
		}
		if id == 0 {
			return fault.Invalid("", "Test %q is not part of the protocol.", r.Test)
		}
		if len(r.Value) > 200 || len(r.Remark) > 300 {
			return fault.Invalid("", "Value or remark is too long.")
		}
		list = append(list, domain.Entry{TestID: id, Raw: r.Value, Remark: r.Remark})
	}
	outside, err := h.svc.EnterResults(c.Actor(), pull.Pull.ID, list)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, obj{"stored": len(list), "outside": outside})
}

func (h *handler) apiStudy(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Study(id)
	if err != nil {
		return err
	}
	list := []obj{}
	for _, m := range v.Matrices {
		for _, r := range m.Rows {
			for i, x := range r.Cells {
				if !x.Has {
					continue
				}
				o := obj{"condition": m.Condition.Code, "month": m.Months[i], "test": r.Test.Test.Code, "text": x.Text, "unit": r.Test.Test.Unit, "outside": x.Result.Outside, "reviewed": x.Result.ReviewedBy != ""}
				if r.Test.Test.Numeric {
					o["value"], o["below"] = x.Result.Value, x.Result.Below
				}
				list = append(list, o)
			}
		}
	}
	return c.JSON(http.StatusOK, obj{"number": v.Study.Number, "product": v.Product.Code, "batch": v.Study.Batch, "status": v.Study.Status, "start": web.FormatDate(v.Study.StartOn), "results": list})
}
