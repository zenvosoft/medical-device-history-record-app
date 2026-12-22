// Package handlers connects HTTP routes to the history record service.
package handlers

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"zenvosoft.com/medical-device-history-record-app/internal/domain"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/auth"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/fault"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/web"
)

type handler struct {
	svc  *domain.Service
	auth *auth.Service
}

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	h := &handler{svc: svc, auth: app.Auth}

	app.Page("GET /dashboard", auth.Viewer, h.overview)

	app.Page("GET /orders", auth.Viewer, h.orderList)
	app.Page("GET /orders.csv", auth.Viewer, h.orderCSV)
	app.Page("GET /orders/new", auth.Operator, h.orderNew)
	app.Page("POST /orders/new", auth.Operator, h.orderStart)
	app.Page("GET /orders/{id}", auth.Viewer, h.orderShow)
	app.Page("GET /orders/{id}/record", auth.Viewer, h.orderRecord)
	app.Page("GET /orders/{id}/entries.csv", auth.Viewer, h.entryCSV)
	app.Page("POST /orders/{id}/note", auth.Operator, h.orderNote)
	app.Page("POST /orders/{id}/sign", auth.Operator, h.sign)
	app.Page("POST /orders/{id}/build", auth.Operator, h.build)
	app.Page("POST /orders/{id}/report", auth.Operator, h.report)
	app.Page("POST /orders/{id}/files", auth.Operator, h.attach)
	app.Page("POST /orders/{id}/release", auth.Supervisor, h.release)
	app.Page("POST /orders/{id}/reject", auth.Supervisor, h.reject)
	app.Page("POST /orders/{id}/remarks", auth.Supervisor, h.remark)
	app.Page("POST /orders/{id}/ship", auth.Operator, h.ship)
	app.Page("GET /units/{id}", auth.Viewer, h.unitShow)
	app.Page("GET /units/{id}/record", auth.Viewer, h.unitRecord)
	app.Page("GET /files/{id}", auth.Viewer, h.file)
	app.Page("POST /entries/{id}/second", auth.Operator, h.second)
	app.Page("POST /entries/{id}/correct", auth.Operator, h.correct)
	app.Page("POST /uses/{id}/out", auth.Operator, h.takeOut)

	app.Page("GET /ncs", auth.Viewer, h.ncList)
	app.Page("GET /ncs.csv", auth.Viewer, h.ncCSV)
	app.Page("GET /ncs/{id}", auth.Viewer, h.ncShow)
	app.Page("POST /ncs/{id}/decide", auth.Supervisor, h.ncDecide)

	app.Page("GET /trace", auth.Viewer, h.trace)
	app.Page("GET /shipments", auth.Viewer, h.shipmentList)
	app.Page("GET /shipments.csv", auth.Viewer, h.shipmentCSV)
	app.Page("POST /shipments/{id}/return", auth.Operator, h.shipmentReturn)

	app.Page("GET /lots", auth.Viewer, h.lotList)
	app.Page("GET /lots/new", auth.Operator, h.lotNew)
	app.Page("POST /lots/new", auth.Operator, h.lotSave)
	app.Page("GET /lots/{id}", auth.Viewer, h.lotShow)
	app.Page("GET /lots/{id}/where.csv", auth.Viewer, h.lotCSV)
	app.Page("GET /lots/{id}/edit", auth.Operator, h.lotEdit)
	app.Page("POST /lots/{id}/edit", auth.Operator, h.lotSave)
	app.Page("POST /lots/{id}/decide", auth.Supervisor, h.lotDecide)

	app.Page("GET /equipment", auth.Viewer, h.equipmentList)
	app.Page("GET /equipment/new", auth.Operator, h.equipmentNew)
	app.Page("POST /equipment/new", auth.Operator, h.equipmentSave)
	app.Page("GET /equipment/{id}", auth.Viewer, h.equipmentShow)
	app.Page("GET /equipment/{id}/edit", auth.Operator, h.equipmentEdit)
	app.Page("POST /equipment/{id}/edit", auth.Operator, h.equipmentSave)

	app.Page("GET /devices", auth.Viewer, h.deviceList)
	app.Page("GET /devices/new", auth.Operator, h.deviceNew)
	app.Page("POST /devices/new", auth.Operator, h.deviceSave)
	app.Page("GET /devices/{id}", auth.Viewer, h.deviceShow)
	app.Page("GET /devices/{id}/edit", auth.Operator, h.deviceEdit)
	app.Page("POST /devices/{id}/edit", auth.Operator, h.deviceSave)
	app.Page("POST /devices/{id}/revisions", auth.Operator, h.masterNew)
	app.Page("GET /revisions/{id}", auth.Viewer, h.masterShow)
	app.Page("POST /revisions/{id}/edit", auth.Operator, h.masterSave)
	app.Page("POST /revisions/{id}/approve", auth.Supervisor, h.masterApprove)
	app.Page("GET /revisions/{id}/step", auth.Operator, h.stepNew)
	app.Page("POST /revisions/{id}/step", auth.Operator, h.stepAdd)
	app.Page("GET /steps/{id}/edit", auth.Operator, h.stepEdit)
	app.Page("POST /steps/{id}/edit", auth.Operator, h.stepSave)
	app.Page("POST /steps/{id}/delete", auth.Operator, h.stepDelete)
	app.Page("GET /revisions/{id}/component", auth.Operator, h.componentNew)
	app.Page("POST /revisions/{id}/component", auth.Operator, h.componentAdd)
	app.Page("GET /components/{id}/edit", auth.Operator, h.componentEdit)
	app.Page("POST /components/{id}/edit", auth.Operator, h.componentSave)
	app.Page("POST /components/{id}/delete", auth.Operator, h.componentDelete)

	app.Page("GET /reports", auth.Viewer, h.reports)
	app.Page("GET /settings", auth.Supervisor, h.settingsForm)
	app.Page("POST /settings", auth.Supervisor, h.settingsSave)

	h.registerAPI(app)
}

// formFault turns the errors of a small form into one message.
func formFault(f *web.Form) error {
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func formDay(f *web.Form, name, label string, required bool) domain.Day {
	return domain.DayOf(f.Date(name, label, required))
}

// pathID reads the ID of an edit page and gives 0 on a page for a new record.
func pathID(c *web.Ctx) (int64, error) {
	if c.R.PathValue("id") == "" {
		return 0, nil
	}
	return c.PathID()
}

// signature checks the password again, so that nobody signs at a screen that
// a colleague left open. Wrong attempts are limited like those of the sign-in.
func (h *handler) signature(c *web.Ctx, f *web.Form, step bool) error {
	v, err := h.svc.Settings()
	if err != nil || (step && !v.PasswordStep) || (!step && !v.Password) {
		return err
	}
	token, err := h.auth.Login(c.Actor(), f.Values.Get("password"), "signature")
	switch {
	case errors.Is(err, auth.ErrBadLogin):
		return fault.Invalid("", "The password is wrong. Nothing was signed.")
	case errors.Is(err, auth.ErrLocked):
		return fault.Invalid("", "Too many wrong passwords. Try again in a few minutes.")
	case err != nil:
		return err
	}
	h.auth.Logout(token) // only the check was wanted, not a session
	return nil
}

func yes(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func (h *handler) overview(c *web.Ctx) error {
	v, err := h.svc.Overview()
	if err != nil {
		return err
	}
	return c.Render("overview", "Overview", v)
}

func (h *handler) trace(c *web.Ctx) error {
	q := c.Query("q")
	found, err := h.svc.Trace(q)
	if err != nil {
		return err
	}
	n := len(found.Units)
	found.Units = found.Units[:min(n, 200)]
	return c.Render("trace", "Trace", struct {
		domain.Found
		Search string
		Total  int
		None   bool
	}{found, q, n, q != "" && n+len(found.Lots)+len(found.Equipment)+len(found.Shipments) == 0})
}

func (h *handler) reports(c *web.Ctx) error {
	f := web.NewForm(nil)
	from, to := domain.Today().AddMonths(-12), domain.Today()
	if c.Query("from") != "" || c.Query("to") != "" {
		f.Values = c.R.URL.Query()
		from, to = formDay(f, "from", "From", true), formDay(f, "to", "To", true)
		if f.OK() && from > to {
			f.Fail("to", "The end is before the start.")
		}
	} else {
		f.Values.Set("from", string(from))
		f.Values.Set("to", string(to))
	}
	d := struct {
		F         *web.Form
		R         domain.Report
		Decisions []web.Point
	}{F: f}
	if f.OK() {
		var err error
		if d.R, err = h.svc.Report(from, to); err != nil {
			return err
		}
		for _, x := range []string{"", domain.DecideRework, domain.DecideScrap, domain.DecideAccept, domain.DecideMistake} {
			if n := d.R.Decisions[x]; n > 0 {
				d.Decisions = append(d.Decisions, web.Point{Label: domain.DecisionText(x), Value: float64(n)})
			}
		}
	}
	return c.Render("reports", "Reports", d)
}

func (h *handler) settingsForm(c *web.Ctx) error {
	v, err := h.svc.Settings()
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"maker": v.Maker, "label": v.Label, "warn_days": fmt.Sprint(v.WarnDays)})
	if v.Password {
		f.Values.Set("password", "on")
	}
	if v.PasswordStep {
		f.Values.Set("password_step", "on")
	}
	return c.Render("settings", "Settings", f)
}

func (h *handler) settingsSave(c *web.Ctx) error {
	f := c.Form()
	v := domain.Settings{Maker: f.Text("maker", "Maker", 200, true), Label: f.Text("label", "Label text", 1000, true), WarnDays: int(f.Int("warn_days", "Days", 0, 365, true)),
		Password: f.Bool("password"), PasswordStep: f.Bool("password_step")}
	if f.OK() {
		err := h.svc.SaveSettings(c.Actor(), v)
		if err == nil {
			return c.Redirect("/settings", "ok", "Settings saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("settings", "Settings", f)
}
