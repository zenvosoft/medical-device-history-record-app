package handlers

import (
	"fmt"

	"zenvosoft.com/medical-device-history-record-app/internal/domain"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/fault"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/web"
)

func (h *handler) lotList(c *web.Ctx) error {
	rows, err := h.svc.Lots(c.Query("q"), c.Query("state"))
	if err != nil {
		return err
	}
	rows, p := web.Paginate(c, rows, 50)
	return c.Render("lots", "Component lots", struct {
		Rows   []domain.LotRow
		Pager  web.Pager
		Search string
		State  string
		States []web.Option
	}{rows, p, c.Query("q"), c.Query("state"), []web.Option{{Value: domain.LotWaiting, Label: "To inspect"}, {Value: domain.LotAccepted, Label: "Accepted"}, {Value: domain.LotRejected, Label: "Rejected"}}})
}

func (h *handler) lotNew(c *web.Ctx) error {
	return c.Render("lot_form", "Receive a component lot", web.NewForm(nil))
}

func (h *handler) lotEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Lot(id)
	if err != nil {
		return err
	}
	l := v.Lot
	if l.State != domain.LotWaiting {
		return fault.Invalid("", "This lot is %s and cannot be changed.", l.State)
	}
	return c.Render("lot_form", "Edit "+l.Title(), web.NewForm(map[string]string{"part": l.Part, "code": l.Code, "supplier": l.Supplier, "certificate": l.Certificate, "quantity": domain.Number(l.Quantity), "expires": string(l.Expires)}))
}

func (h *handler) lotSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	l := domain.Lot{Part: f.Text("part", "Part number", 40, true), Code: f.Text("code", "Lot", 60, true), Supplier: f.Text("supplier", "Supplier", 100, true), Certificate: f.Text("certificate", "Certificate", 100, false),
		Quantity: f.Float("quantity", "Quantity", 0.000001, 1e9, true), Expires: formDay(f, "expires", "Expires", false)}
	l.ID = id
	if f.OK() {
		id, err := h.svc.SaveLot(c.Actor(), l)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/lots/%d", id), "ok", "Lot saved. It can be used once quality accepts it.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("lot_form", "Component lot", f)
}

func (h *handler) lotShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Lot(id)
	if err != nil {
		return err
	}
	return c.Render("lot", v.Lot.Title(), v)
}

func (h *handler) lotCSV(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Lot(id)
	if err != nil {
		return err
	}
	out := [][]string{}
	for _, p := range v.Where {
		row := []string{v.Lot.Part, v.Lot.Code, p.Order.Number, p.Device.Ref, p.Order.LotCode, p.Unit.Serial, domain.Number(p.Quantity), yes(p.Removed), p.Status()}
		if len(p.Shipped) == 0 {
			out = append(out, append(row, "", "", ""))
		}
		for _, x := range p.Shipped {
			out = append(out, append(append([]string{}, row...), x.Customer, string(x.Day), fmt.Sprint(x.Quantity)))
		}
	}
	return c.CSV("where-used.csv", []string{"part", "part_lot", "record", "ref", "lot", "serial", "quantity", "taken_out", "status", "customer", "shipped_on", "shipped"}, out)
}

func (h *handler) lotDecide(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	note := f.Text("note", "Note", 500, false)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.DecideLot(c.Actor(), id, f.Get("state"), note); err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/lots/%d", id), "ok", "Decision saved.")
}

func (h *handler) equipmentList(c *web.Ctx) error {
	list, err := h.svc.EquipmentList()
	if err != nil {
		return err
	}
	return c.Render("equipment", "Equipment", struct {
		Rows  []domain.Equipment
		Today domain.Day
	}{list, domain.Today()})
}

type equipmentForm struct {
	F  *web.Form
	ID int64
}

func (h *handler) equipmentNew(c *web.Ctx) error {
	return c.Render("equipment_form", "New equipment", equipmentForm{F: web.NewForm(nil)})
}

func (h *handler) equipmentEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.EquipmentDetail(id, "")
	if err != nil {
		return err
	}
	e := v.Equipment
	f := web.NewForm(map[string]string{"code": e.Code, "name": e.Name, "due": string(e.Due), "report": e.Report})
	if e.Active {
		f.Values.Set("active", "on")
	}
	return c.Render("equipment_form", "Edit "+e.Title(), equipmentForm{f, id})
}

func (h *handler) equipmentSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	e := domain.Equipment{Code: f.Text("code", "Number", 40, true), Name: f.Text("name", "Name", 100, true), Due: formDay(f, "due", "Calibrated until", false), Report: f.Text("report", "Report", 100, false), Active: f.Bool("active")}
	e.ID = id
	if f.OK() {
		id, err := h.svc.SaveEquipment(c.Actor(), e)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/equipment/%d", id), "ok", "Equipment saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("equipment_form", "Equipment", equipmentForm{f, id})
}

func (h *handler) equipmentShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	from := domain.Day(c.Query("from"))
	if _, ok := domain.ParseDay(string(from)); !ok && from != "" {
		return fault.Invalid("", "Write the day as YYYY-MM-DD.")
	}
	v, err := h.svc.EquipmentDetail(id, from)
	if err != nil {
		return err
	}
	rows, p := web.Paginate(c, v.Entries, 100)
	v.Entries = rows
	return c.Render("equipment_show", v.Equipment.Title(), struct {
		domain.EquipmentView
		Pager web.Pager
		From  domain.Day
		Today domain.Day
	}{v, p, from, domain.Today()})
}
