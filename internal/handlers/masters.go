package handlers

import (
	"fmt"

	"zenvosoft.com/medical-device-history-record-app/internal/domain"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/fault"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/web"
)

func (h *handler) deviceList(c *web.Ctx) error {
	rows, err := h.svc.Devices(c.Query("q"))
	if err != nil {
		return err
	}
	rows, p := web.Paginate(c, rows, 50)
	return c.Render("devices", "Devices", struct {
		Rows   []domain.DeviceRow
		Pager  web.Pager
		Search string
	}{rows, p, c.Query("q")})
}

var trackings = []web.Option{{Value: domain.BySerial, Label: "Each device has a serial number"}, {Value: domain.ByLot, Label: "The lot shares one record"}}

type deviceForm struct {
	F         *web.Form
	ID        int64
	Trackings []web.Option
}

func (h *handler) deviceNew(c *web.Ctx) error {
	v, err := h.svc.Settings()
	if err != nil {
		return err
	}
	return c.Render("device_form", "New device", deviceForm{F: web.NewForm(map[string]string{"label": v.Label, "next_serial": "1", "shelf_months": "0", "tracking": domain.BySerial}), Trackings: trackings})
}

func (h *handler) deviceEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Device(id)
	if err != nil {
		return err
	}
	d := v.Device
	f := web.NewForm(map[string]string{"ref": d.Ref, "name": d.Name, "di": d.DI, "tracking": d.Tracking, "prefix": d.Prefix, "next_serial": fmt.Sprint(d.NextSerial), "shelf_months": fmt.Sprint(d.ShelfMonths), "label": d.Label})
	if d.Active {
		f.Values.Set("active", "on")
	}
	return c.Render("device_form", "Edit "+d.Title(), deviceForm{f, id, trackings})
}

func (h *handler) deviceSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	d := domain.Device{Ref: f.Text("ref", "Catalogue number", 40, true), Name: f.Text("name", "Name", 100, true), DI: f.Text("di", "Device identifier", 14, false), Tracking: f.Choice("tracking", "Tracking", trackings, true),
		Prefix: f.Text("prefix", "Prefix", 15, false), NextSerial: int(f.Int("next_serial", "Next serial number", 1, 99_999_999, true)), ShelfMonths: int(f.Int("shelf_months", "Months", 0, 600, true)),
		Label: f.Text("label", "Label text", 1000, true), Active: f.Bool("active")}
	d.ID = id
	if f.OK() {
		id, err := h.svc.SaveDevice(c.Actor(), d)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/devices/%d", id), "ok", "Device saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("device_form", "Device", deviceForm{f, id, trackings})
}

func (h *handler) deviceShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Device(id)
	if err != nil {
		return err
	}
	return c.Render("device", v.Device.Title(), struct {
		domain.DeviceView
		F *web.Form
	}{v, web.NewForm(nil)})
}

func masterURL(id int64) string { return fmt.Sprintf("/revisions/%d", id) }

func (h *handler) masterNew(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason, documents := f.Text("reason", "Reason", 500, true), f.Text("documents", "Documents", 1000, false)
	if !f.OK() {
		return formFault(f)
	}
	m, err := h.svc.NewMaster(c.Actor(), id, reason, documents)
	if err != nil {
		return err
	}
	return c.Redirect(masterURL(m), "ok", "Draft started. Add the steps and components.")
}

func (h *handler) masterShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Master(id)
	if err != nil {
		return err
	}
	s, err := h.svc.Settings()
	if err != nil {
		return err
	}
	return c.Render("master", fmt.Sprintf("%s revision %d", v.Device.Ref, v.Master.Revision), struct {
		domain.MasterView
		F        *web.Form
		Password bool
	}{v, web.NewForm(map[string]string{"reason": v.Master.Reason, "documents": v.Master.Documents}), s.Password})
}

func (h *handler) masterSave(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason, documents := f.Text("reason", "Reason", 500, true), f.Text("documents", "Documents", 1000, false)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.SaveMaster(c.Actor(), id, reason, documents); err != nil {
		return err
	}
	return c.Redirect(masterURL(id), "ok", "Saved.")
}

func (h *handler) masterApprove(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.signature(c, c.Form(), false); err != nil {
		return err
	}
	if err := h.svc.Approve(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect(masterURL(id), "ok", "Approved. New records use this revision.")
}

var kinds = []web.Option{{Value: domain.KindWork, Label: "Work: done and signed"}, {Value: domain.KindCheck, Label: "Check: passed or failed"}, {Value: domain.KindMeasure, Label: "Measurement: number within limits"}, {Value: domain.KindLabel, Label: "Label: scan equals the expected text"}}

type stepForm struct {
	F      *web.Form
	Master domain.MasterView
	Kinds  []web.Option
	ID     int64
}

func (h *handler) stepForm(f *web.Form, master, id int64) (stepForm, error) {
	m, err := h.svc.Master(master)
	if err == nil && m.Master.Approved() {
		err = fault.Invalid("", "Revision %d is approved and no longer changes. Start a new revision.", m.Master.Revision)
	}
	return stepForm{f, m, kinds, id}, err
}

func (h *handler) stepNew(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, err := h.stepForm(web.NewForm(nil), id, 0)
	if err != nil {
		return err
	}
	last := 0
	if n := len(d.Master.Steps); n > 0 {
		last = d.Master.Steps[n-1].Position
	}
	d.F.Values.Set("position", fmt.Sprint(last/10*10+10))
	return c.Render("step_form", "New step", d)
}

func (h *handler) stepEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	x, err := h.svc.Step(id)
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"position": fmt.Sprint(x.Position), "name": x.Name, "instruction": x.Instruction, "kind": x.Kind, "unit": x.Unit})
	if x.HasMin {
		f.Values.Set("min", domain.Number(x.Min))
	}
	if x.HasMax {
		f.Values.Set("max", domain.Number(x.Max))
	}
	for name, on := range map[string]bool{"once": x.Once, "equipment": x.Equipment, "second": x.Second} {
		if on {
			f.Values.Set(name, "on")
		}
	}
	d, err := h.stepForm(f, x.MasterID, id)
	if err != nil {
		return err
	}
	return c.Render("step_form", "Edit step "+x.Title(), d)
}

func (h *handler) stepAdd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return h.stepStore(c, id, 0)
}

func (h *handler) stepSave(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	x, err := h.svc.Step(id)
	if err != nil {
		return err
	}
	return h.stepStore(c, x.MasterID, id)
}

func (h *handler) stepStore(c *web.Ctx, master, id int64) error {
	f := c.Form()
	x := domain.Step{MasterID: master, Position: int(f.Int("position", "Number", 1, 9999, true)), Name: f.Text("name", "Name", 100, true), Instruction: f.Text("instruction", "Instruction", 2000, false),
		Kind: f.Choice("kind", "Kind", kinds, true), Unit: f.Text("unit", "Unit", 20, false), HasMin: f.Get("min") != "", HasMax: f.Get("max") != "",
		Min: f.Float("min", "Lower limit", -1e12, 1e12, false), Max: f.Float("max", "Upper limit", -1e12, 1e12, false),
		Once: f.Bool("once"), Equipment: f.Bool("equipment"), Second: f.Bool("second")}
	x.ID = id
	if f.OK() {
		err := h.svc.SaveStep(c.Actor(), x)
		if err == nil {
			return c.Redirect(masterURL(master), "ok", "Step saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := h.stepForm(f, master, id)
	if err != nil {
		return err
	}
	return c.RenderInvalid("step_form", "Step", d)
}

func (h *handler) stepDelete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	m, err := h.svc.DeleteStep(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(masterURL(m), "ok", "Step removed.")
}

type componentForm struct {
	F      *web.Form
	Master domain.MasterView
	Steps  []web.Option
}

func (h *handler) componentForm(f *web.Form, master int64) (componentForm, error) {
	d, err := h.stepForm(f, master, 0)
	out := componentForm{F: f, Master: d.Master}
	for _, s := range d.Master.Steps {
		out.Steps = append(out.Steps, web.Option{Value: fmt.Sprint(s.ID), Label: s.Title()})
	}
	return out, err
}

func (h *handler) componentNew(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, err := h.componentForm(web.NewForm(map[string]string{"per_unit": "1", "unit": "pcs"}), id)
	if err != nil {
		return err
	}
	return c.Render("component_form", "New component", d)
}

func (h *handler) componentEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	x, err := h.svc.Component(id)
	if err != nil {
		return err
	}
	d, err := h.componentForm(web.NewForm(map[string]string{"part": x.Part, "name": x.Name, "per_unit": domain.Number(x.PerUnit), "unit": x.Unit, "step_id": fmt.Sprint(x.StepID)}), x.MasterID)
	if err != nil {
		return err
	}
	return c.Render("component_form", "Edit "+x.Part, d)
}

func (h *handler) componentAdd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return h.componentStore(c, id, 0)
}

func (h *handler) componentSave(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	x, err := h.svc.Component(id)
	if err != nil {
		return err
	}
	return h.componentStore(c, x.MasterID, id)
}

func (h *handler) componentStore(c *web.Ctx, master, id int64) error {
	f := c.Form()
	x := domain.Component{MasterID: master, StepID: f.ID("step_id", "Step", true), Part: f.Text("part", "Part number", 40, true), Name: f.Text("name", "Name", 100, true),
		PerUnit: f.Float("per_unit", "Quantity", 0.000001, 1e6, true), Unit: f.Text("unit", "Unit", 20, true)}
	x.ID = id
	if f.OK() {
		err := h.svc.SaveComponent(c.Actor(), x)
		if err == nil {
			return c.Redirect(masterURL(master), "ok", "Component saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := h.componentForm(f, master)
	if err != nil {
		return err
	}
	return c.RenderInvalid("component_form", "Component", d)
}

func (h *handler) componentDelete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	m, err := h.svc.DeleteComponent(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(masterURL(m), "ok", "Component removed.")
}
