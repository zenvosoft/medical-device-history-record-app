package handlers

import (
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"zenvosoft.com/medical-device-history-record-app/internal/domain"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/fault"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/web"
)

func orderURL(id int64) string { return fmt.Sprintf("/orders/%d", id) }

// place is the page to go back to: the device, or the order.
func place(order, unit int64) string {
	if unit != 0 {
		return fmt.Sprintf("/units/%d", unit)
	}
	return orderURL(order)
}

func (h *handler) orderList(c *web.Ctx) error {
	rows, err := h.svc.Orders(c.Query("q"), c.Query("state"))
	if err != nil {
		return err
	}
	rows, p := web.Paginate(c, rows, 50)
	return c.Render("orders", "Records", struct {
		Rows   []domain.OrderRow
		Pager  web.Pager
		Search string
		State  string
		States []web.Option
		Export string
	}{rows, p, c.Query("q"), c.Query("state"), []web.Option{{Value: "ready", Label: "Ready for release"}, {Value: domain.OrderOpen, Label: "Open"}, {Value: domain.OrderReleased, Label: "Released"}, {Value: domain.OrderRejected, Label: "Rejected"}},
		url.Values{"q": {c.Query("q")}, "state": {c.Query("state")}}.Encode()})
}

func (h *handler) orderCSV(c *web.Ctx) error {
	rows, err := h.svc.Orders(c.Query("q"), c.Query("state"))
	if err != nil {
		return err
	}
	out := make([][]string, len(rows))
	for i, r := range rows {
		out[i] = []string{r.Order.Number, r.Device.Ref, r.Device.Name, r.Order.LotCode, fmt.Sprint(r.Revision), string(r.Order.Made), string(r.Order.Expires), r.Order.State,
			fmt.Sprint(r.Order.Quantity), fmt.Sprint(r.Good), fmt.Sprint(r.Order.Good), string(domain.DayOf(r.Order.ClosedAt)), r.Order.ClosedBy}
	}
	return c.CSV("records.csv", []string{"record", "ref", "device", "lot", "revision", "made", "expires", "state", "planned", "good", "released", "closed_on", "closed_by"}, out)
}

type orderForm struct {
	F       *web.Form
	Devices []web.Option
}

func (h *handler) orderForm(f *web.Form) (orderForm, error) {
	rows, err := h.svc.Devices("")
	d := orderForm{F: f}
	for _, r := range rows {
		if r.Device.Active && r.Current.ID != 0 {
			d.Devices = append(d.Devices, web.Option{Value: fmt.Sprint(r.Device.ID), Label: r.Device.Title()})
		}
	}
	return d, err
}

func (h *handler) orderNew(c *web.Ctx) error {
	d, err := h.orderForm(web.NewForm(map[string]string{"made": string(domain.Today()), "device_id": c.Query("device")}))
	if err != nil {
		return err
	}
	return c.Render("order_new", "New record", d)
}

func (h *handler) orderStart(c *web.Ctx) error {
	f := c.Form()
	o := domain.Order{DeviceID: f.ID("device_id", "Device", true), LotCode: f.Text("lot_code", "Lot", 20, true), Quantity: int(f.Int("quantity", "Quantity", 1, 1_000_000, true)),
		Made: formDay(f, "made", "Day of production", true), Note: f.Text("note", "Note", 500, false)}
	if f.OK() {
		id, err := h.svc.StartOrder(c.Actor(), o)
		if err == nil {
			return c.Redirect(orderURL(id), "ok", "Record started.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := h.orderForm(f)
	if err != nil {
		return err
	}
	return c.RenderInvalid("order_new", "New record", d)
}

type orderData struct {
	domain.OrderView
	F *web.Form
}

func (h *handler) show(c *web.Ctx, name string, unit bool) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	order, one := id, int64(0)
	if unit {
		one = id
		if order, err = h.svc.UnitOrder(id); err != nil {
			return err
		}
	}
	v, err := h.svc.Order(c.Actor(), order, one)
	if err != nil {
		return err
	}
	if unit && !v.Device.Serial() {
		return c.Redirect(orderURL(order), "", "")
	}
	title := v.Order.Number
	if unit {
		title += ", " + v.Unit.Serial
	}
	return c.Render(name, title, orderData{v, web.NewForm(map[string]string{"note": v.Order.Note, "day": string(domain.Today())})})
}

func (h *handler) orderShow(c *web.Ctx) error   { return h.show(c, "order", false) }
func (h *handler) orderRecord(c *web.Ctx) error { return h.show(c, "record", false) }
func (h *handler) unitShow(c *web.Ctx) error    { return h.show(c, "unit", true) }
func (h *handler) unitRecord(c *web.Ctx) error  { return h.show(c, "record", true) }

func (h *handler) entryCSV(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Order(c.Actor(), id, 0)
	if err != nil {
		return err
	}
	out := make([][]string, len(v.Entries))
	for i, e := range v.Entries {
		value := ""
		if e.Step.Kind == domain.KindMeasure {
			value = domain.Number(e.Entry.Value)
		}
		out[i] = []string{v.Order.Number, v.Order.LotCode, e.Unit.Serial, fmt.Sprint(e.Step.Position), e.Step.Name, value, e.Step.Unit, yes(e.Entry.Pass), e.Equipment.Code, e.Entry.By,
			e.Entry.CreatedAt.Local().Format("2006-01-02 15:04:05"), e.Entry.SecondBy, e.Entry.Note, e.Entry.VoidReason}
	}
	return c.CSV(v.Order.Number+".csv", []string{"record", "lot", "serial", "step", "name", "value", "unit", "passed", "equipment", "signed_by", "signed_at", "checked_by", "note", "void"}, out)
}

// act runs a small form on the page of an order. The hidden field unit leads
// back to the device.
func (h *handler) act(c *web.Ctx, done string, do func(order, unit int64, f *web.Form) error) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	unit := f.ID("unit", "Device", false)
	if !f.OK() {
		return formFault(f)
	}
	if err := do(id, unit, f); err != nil {
		return err
	}
	return c.Redirect(place(id, unit), "ok", done)
}

func (h *handler) orderNote(c *web.Ctx) error {
	return h.act(c, "Note saved.", func(id, _ int64, f *web.Form) error {
		note := f.Text("note", "Note", 500, false)
		if !f.OK() {
			return formFault(f)
		}
		return h.svc.SetNote(c.Actor(), id, note)
	})
}

func (h *handler) sign(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	unit := f.ID("unit", "Device", false)
	r := domain.Result{Order: id, Unit: unit, Step: f.ID("step", "Step", true), Scan: f.Text("scan", "Scan", 200, false), Equipment: f.ID("equipment", "Equipment", false), Note: f.Text("note", "Note", 500, false)}
	if at := f.ID("at", "Device", false); at != 0 {
		r.Unit = at // the record of a lot
	}
	st, err := h.svc.Step(r.Step)
	if err != nil {
		return err
	}
	switch st.Kind {
	case domain.KindMeasure:
		r.Value = f.Float("value", "Measured value", -1e12, 1e12, true)
	case domain.KindCheck:
		switch f.Get("result") {
		case "pass":
			r.Pass = true
		case "fail":
		default:
			f.Fail("result", "Choose passed or failed.")
		}
	}
	if !f.OK() {
		return formFault(f)
	}
	if err := h.signature(c, f, true); err != nil {
		return err
	}
	_, n, err := h.svc.Record(c.Actor(), r)
	if err != nil {
		return err
	}
	if n.ID != 0 {
		return c.Redirect(place(id, unit), "warn", "Recorded as not passed. "+n.Ref()+" is open and waits for quality.")
	}
	return c.Redirect(place(id, unit), "ok", "Signed.")
}

func (h *handler) build(c *web.Ctx) error {
	return h.act(c, "Component recorded.", func(id, unit int64, f *web.Form) error {
		x := domain.Use{OrderID: id, UnitID: unit, ComponentID: f.ID("component", "Component", true), LotID: f.ID("lot", "Component lot", true),
			Quantity: f.Float("quantity", "Quantity", 0, 1e9, false), PartSerial: f.Text("part_serial", "Serial number of the part", 60, false)}
		if !f.OK() {
			return formFault(f)
		}
		return h.svc.Build(c.Actor(), x)
	})
}

func (h *handler) report(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	n := domain.NC{OrderID: id, UnitID: f.ID("unit", "Device", false), Text: f.Text("text", "What is wrong", 1000, true)}
	if !f.OK() {
		return formFault(f)
	}
	n, err = h.svc.ReportNC(c.Actor(), n)
	if err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/ncs/%d", n.ID), "ok", "Reported. Work stops until quality decides.")
}

func (h *handler) attach(c *web.Ctx) error {
	return h.act(c, "File attached.", func(id, _ int64, f *web.Form) error {
		title := f.Text("title", "Title", 100, true)
		if !f.OK() {
			return formFault(f)
		}
		raw, err := c.Upload("file")
		if err != nil || len(raw) == 0 {
			return fault.Invalid("", "Choose a file.")
		}
		return h.svc.Attach(c.Actor(), id, title, c.R.MultipartForm.File["file"][0].Filename, raw)
	})
}

func (h *handler) file(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	a, kind, data, err := h.svc.File(id)
	if err != nil {
		return err
	}
	head := c.W.Header()
	head.Set("Content-Type", kind)
	head.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": a.Name}))
	head.Set("Content-Length", strconv.Itoa(len(data)))
	head.Set("X-Content-Type-Options", "nosniff")
	c.W.WriteHeader(http.StatusOK)
	_, err = c.W.Write(data)
	return err
}

func (h *handler) release(c *web.Ctx) error {
	return h.act(c, "Released. The devices can be shipped.", func(id, _ int64, f *web.Form) error {
		note := f.Text("note", "Note", 500, false)
		if !f.Bool("reviewed") {
			f.Fail("reviewed", "Tick that you reviewed the record.")
		}
		if !f.OK() {
			return formFault(f)
		}
		if err := h.signature(c, f, false); err != nil {
			return err
		}
		return h.svc.Release(c.Actor(), id, note)
	})
}

func (h *handler) reject(c *web.Ctx) error {
	return h.act(c, "Rejected. The record is closed.", func(id, _ int64, f *web.Form) error {
		reason := f.Text("reason", "Reason", 500, true)
		if !f.OK() {
			return formFault(f)
		}
		if err := h.signature(c, f, false); err != nil {
			return err
		}
		return h.svc.RejectOrder(c.Actor(), id, reason)
	})
}

func (h *handler) remark(c *web.Ctx) error {
	return h.act(c, "Remark added.", func(id, _ int64, f *web.Form) error {
		text := f.Text("text", "Remark", 1000, true)
		if !f.OK() {
			return formFault(f)
		}
		return h.svc.AddAddendum(c.Actor(), id, text)
	})
}

func (h *handler) ship(c *web.Ctx) error {
	return h.act(c, "Shipment recorded.", func(id, _ int64, f *web.Form) error {
		x := domain.Shipment{OrderID: id, Customer: f.Text("customer", "Customer", 120, true), Reference: f.Text("reference", "Delivery note", 60, false), Day: formDay(f, "day", "Day", true),
			Quantity: int(f.Int("quantity", "Quantity", 1, 1_000_000, false))}
		var units []int64
		for name := range f.Values {
			if s, ok := strings.CutPrefix(name, "ship_"); ok {
				if u, err := strconv.ParseInt(s, 10, 64); err == nil {
					units = append(units, u)
				}
			}
		}
		if !f.OK() {
			return formFault(f)
		}
		return h.svc.Ship(c.Actor(), x, units)
	})
}

func (h *handler) second(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.signature(c, c.Form(), true); err != nil {
		return err
	}
	e, err := h.svc.Second(c.Actor(), id)
	if err != nil {
		return err
	}
	return h.back(c, e.OrderID, e.UnitID, "Checked and signed.")
}

// back returns to the device of a lot or serial number.
func (h *handler) back(c *web.Ctx, order, unit int64, text string) error {
	return c.Redirect(place(order, unit), "ok", text) // a lot leads on to its order
}

func (h *handler) correct(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason := f.Text("reason", "Reason", 300, true)
	if !f.OK() {
		return formFault(f)
	}
	e, err := h.svc.Correct(c.Actor(), c.User.Can("supervisor"), id, reason)
	if err != nil {
		return err
	}
	return h.back(c, e.OrderID, e.UnitID, "Entry taken back. It stays readable in the record.")
}

func (h *handler) takeOut(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason := f.Text("reason", "Reason", 300, true)
	if !f.OK() {
		return formFault(f)
	}
	x, err := h.svc.TakeOut(c.Actor(), id, f.Bool("back"), reason)
	if err != nil {
		return err
	}
	return h.back(c, x.OrderID, x.UnitID, "Component taken out.")
}

func (h *handler) ncList(c *web.Ctx) error {
	rows, err := h.svc.NCs(c.Query("q"), c.Query("state"))
	if err != nil {
		return err
	}
	rows, p := web.Paginate(c, rows, 50)
	states := []web.Option{{Value: "open", Label: "Open"}}
	for _, x := range []string{domain.DecideRework, domain.DecideScrap, domain.DecideAccept, domain.DecideMistake} {
		states = append(states, web.Option{Value: x, Label: domain.DecisionText(x)})
	}
	return c.Render("ncs", "Nonconformances", struct {
		Rows   []domain.NCRow
		Pager  web.Pager
		Search string
		State  string
		States []web.Option
		Export string
	}{rows, p, c.Query("q"), c.Query("state"), states, url.Values{"q": {c.Query("q")}, "state": {c.Query("state")}}.Encode()})
}

func (h *handler) ncCSV(c *web.Ctx) error {
	rows, err := h.svc.NCs(c.Query("q"), c.Query("state"))
	if err != nil {
		return err
	}
	out := make([][]string, len(rows))
	for i, r := range rows {
		out[i] = []string{r.NC.Ref(), r.Order.Number, r.Order.Product.Ref, r.Order.LotCode, r.Unit.Serial, string(domain.DayOf(r.NC.CreatedAt)), r.NC.By, r.NC.Text, r.NC.DecisionText(), fmt.Sprint(r.NC.Lost), r.NC.Reason, r.NC.DecidedBy, string(domain.DayOf(r.NC.DecidedAt))}
	}
	return c.CSV("nonconformances.csv", []string{"nc", "record", "ref", "lot", "serial", "reported_on", "reported_by", "text", "decision", "scrapped", "reason", "decided_by", "decided_on"}, out)
}

type ncData struct {
	domain.NCView
	F         *web.Form
	Decisions []web.Option
	Restart   []web.Option // steps where rework can start
}

func (h *handler) ncData(id int64, f *web.Form) (ncData, error) {
	v, err := h.svc.NC(id)
	d := ncData{NCView: v, F: f}
	for _, x := range []string{domain.DecideRework, domain.DecideScrap, domain.DecideAccept, domain.DecideMistake} {
		if (x == domain.DecideMistake && v.NC.EntryID == 0) || (x == domain.DecideScrap && v.Serial && v.NC.UnitID == 0) {
			continue
		}
		d.Decisions = append(d.Decisions, web.Option{Value: x, Label: domain.DecisionText(x)})
	}
	for _, s := range v.Steps {
		d.Restart = append(d.Restart, web.Option{Value: fmt.Sprint(s.ID), Label: s.Title()})
	}
	return d, err
}

func (h *handler) ncShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, err := h.ncData(id, web.NewForm(nil))
	if err != nil {
		return err
	}
	return c.Render("nc", d.NC.Ref(), d)
}

func (h *handler) ncDecide(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	x := domain.Decision{ID: id, What: f.Text("what", "Decision", 20, true), FromStep: f.ID("from_step", "Step", false), Lost: int(f.Int("lost", "Scrapped pieces", 1, 1_000_000, false)), Reason: f.Text("reason", "Reason", 1000, true)}
	if f.OK() {
		if err = h.signature(c, f, false); err == nil {
			_, err = h.svc.Decide(c.Actor(), x)
		}
		if err == nil {
			return c.Redirect(fmt.Sprintf("/ncs/%d", id), "ok", "Decision signed.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := h.ncData(id, f)
	if err != nil {
		return err
	}
	return c.RenderInvalid("nc", d.NC.Ref(), d)
}

func (h *handler) shipmentList(c *web.Ctx) error {
	rows, err := h.svc.Shipments(c.Query("q"))
	if err != nil {
		return err
	}
	rows, p := web.Paginate(c, rows, 50)
	return c.Render("shipments", "Shipments", struct {
		Rows   []domain.ShipmentRow
		Pager  web.Pager
		Search string
		Today  domain.Day
	}{rows, p, c.Query("q"), domain.Today()})
}

func (h *handler) shipmentCSV(c *web.Ctx) error {
	rows, err := h.svc.Shipments(c.Query("q"))
	if err != nil {
		return err
	}
	out := make([][]string, len(rows))
	for i, r := range rows {
		out[i] = []string{string(r.Shipment.Day), r.Shipment.Customer, r.Shipment.Reference, r.Order.Product.Ref, r.Order.Product.Name, r.Order.LotCode, r.Unit.Serial, fmt.Sprint(r.Shipment.Quantity),
			domain.UDI(r.Order.Product, r.Order, r.Unit), string(r.Shipment.Returned), r.Shipment.ReturnNote}
	}
	return c.CSV("shipments.csv", []string{"day", "customer", "delivery_note", "ref", "device", "lot", "serial", "quantity", "udi", "returned", "return_note"}, out)
}

func (h *handler) shipmentReturn(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	day, note := formDay(f, "day", "Day", true), f.Text("note", "Reason", 300, true)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.Return(c.Actor(), id, day, note); err != nil {
		return err
	}
	return c.Redirect("/shipments", "ok", "Return recorded.")
}
