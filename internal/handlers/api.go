package handlers

import (
	"net/http"

	"zenvosoft.com/medical-device-history-record-app/internal/domain"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/auth"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/fault"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/web"
)

func (h *handler) registerAPI(app *web.App) {
	app.API("GET /api/v1/records/{number}", auth.Viewer, h.apiRecord)
	app.API("GET /api/v1/devices/{serial}", auth.Viewer, h.apiDevice)
	app.API("GET /api/v1/component-lots", auth.Viewer, h.apiWhere)
	app.API("POST /api/v1/records/{number}/results", auth.Operator, h.apiResult)
	app.API("POST /api/v1/component-lots", auth.Operator, h.apiReceive)
}

type apiUnit struct {
	Serial   string `json:"serial,omitempty"`
	NextStep int    `json:"next_step,omitempty"`
	Finished bool   `json:"finished"`
	Scrapped bool   `json:"scrapped"`
	OnHold   string `json:"on_hold,omitempty"`
}

type apiEntry struct {
	Step      int      `json:"step"`
	Name      string   `json:"name"`
	Value     *float64 `json:"value,omitempty"`
	Unit      string   `json:"unit,omitempty"`
	Passed    bool     `json:"passed"`
	Counts    bool     `json:"counts"`
	Equipment string   `json:"equipment,omitempty"`
	By        string   `json:"signed_by"`
	At        string   `json:"signed_at"`
	Second    string   `json:"checked_by,omitempty"`
}

type apiPart struct {
	Part     string  `json:"part"`
	Lot      string  `json:"lot"`
	Quantity float64 `json:"quantity"`
	Serial   string  `json:"serial,omitempty"`
}

type apiRecord struct {
	Record   string     `json:"record"`
	Ref      string     `json:"ref"`
	Device   string     `json:"device"`
	Lot      string     `json:"lot"`
	Serial   string     `json:"serial,omitempty"`
	UDI      string     `json:"udi,omitempty"`
	Revision int        `json:"revision"`
	Made     domain.Day `json:"made"`
	Expires  domain.Day `json:"expires,omitempty"`
	State    string     `json:"state"`
	Scrapped bool       `json:"scrapped,omitempty"`
	Planned  int        `json:"planned"`
	Good     int        `json:"good"`
	Missing  []string   `json:"missing"`
	Units    []apiUnit  `json:"units,omitempty"`
	Entries  []apiEntry `json:"entries,omitempty"`
	Parts    []apiPart  `json:"parts,omitempty"`
}

func toAPI(v domain.OrderView) apiRecord {
	out := apiRecord{Record: v.Order.Number, Ref: v.Device.Ref, Device: v.Device.Name, Lot: v.Order.LotCode, UDI: v.UDI, Revision: v.Revision, Made: v.Order.Made, Expires: v.Order.Expires,
		State: v.Order.State, Planned: v.Order.Quantity, Good: v.Good, Missing: []string{}}
	if v.Order.Open() {
		out.Missing = append(out.Missing, v.Gaps...)
	}
	return out
}

func (h *handler) apiRecord(c *web.Ctx) error {
	id, err := h.svc.FindOrder(c.R.PathValue("number"))
	if err != nil {
		return err
	}
	v, err := h.svc.Order(c.Actor(), id, 0)
	if err != nil {
		return err
	}
	out := toAPI(v)
	for _, u := range v.Units {
		x := apiUnit{Serial: u.Unit.Serial, Finished: u.Finished, Scrapped: u.Unit.Scrapped, NextStep: u.Next.Position}
		if u.Held.ID != 0 {
			x.OnHold = u.Held.Ref()
		}
		out.Units = append(out.Units, x)
	}
	return c.JSON(http.StatusOK, out)
}

// apiDevice gives the whole record of one device.
func (h *handler) apiDevice(c *web.Ctx) error {
	u, err := h.svc.FindUnit(c.R.PathValue("serial"))
	if err != nil {
		return err
	}
	v, err := h.svc.Order(c.Actor(), u.OrderID, u.ID)
	if err != nil {
		return err
	}
	out := toAPI(v)
	out.Serial, out.Scrapped = u.Serial, u.Scrapped
	for _, e := range v.Entries {
		x := apiEntry{Step: e.Step.Position, Name: e.Step.Name, Unit: e.Step.Unit, Passed: e.Entry.Pass, Counts: e.Entry.VoidBy == "", Equipment: e.Equipment.Code, By: e.Entry.By,
			At: e.Entry.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"), Second: e.Entry.SecondBy}
		if e.Step.Kind == domain.KindMeasure {
			value := e.Entry.Value
			x.Value = &value
		}
		out.Entries = append(out.Entries, x)
	}
	for _, p := range v.Uses {
		if p.Use.OutBy == "" {
			out.Parts = append(out.Parts, apiPart{p.Lot.Part, p.Lot.Code, p.Use.Quantity, p.Use.PartSerial})
		}
	}
	return c.JSON(http.StatusOK, out)
}

type apiPlace struct {
	Record    string   `json:"record"`
	Ref       string   `json:"ref"`
	Lot       string   `json:"lot"`
	Serial    string   `json:"serial,omitempty"`
	Quantity  float64  `json:"quantity"`
	TakenOut  bool     `json:"taken_out"`
	Status    string   `json:"status"`
	Customers []string `json:"customers"`
}

type apiLot struct {
	Part     string     `json:"part"`
	Lot      string     `json:"lot"`
	State    string     `json:"state"`
	Quantity float64    `json:"quantity"`
	Left     float64    `json:"left"`
	Expires  domain.Day `json:"expires,omitempty"`
	Created  bool       `json:"created,omitempty"`
	Where    []apiPlace `json:"where_used,omitempty"`
}

// apiWhere tells where a component lot was built in and who received it.
func (h *handler) apiWhere(c *web.Ctx) error {
	part, code := c.Query("part"), c.Query("lot")
	if part == "" || code == "" {
		return fault.Invalid("", "Give part and lot.")
	}
	rows, err := h.svc.Lots("", "")
	if err != nil {
		return err
	}
	out := []apiLot{}
	for _, r := range rows {
		if r.Lot.Part != part || r.Lot.Code != code {
			continue
		}
		v, err := h.svc.Lot(r.Lot.ID)
		if err != nil {
			return err
		}
		x := apiLot{Part: part, Lot: code, State: r.Lot.State, Quantity: r.Lot.Quantity, Left: r.Left, Expires: r.Lot.Expires}
		for _, p := range v.Where {
			y := apiPlace{p.Order.Number, p.Device.Ref, p.Order.LotCode, p.Unit.Serial, p.Quantity, p.Removed, p.Status(), []string{}}
			for _, s := range p.Shipped {
				y.Customers = append(y.Customers, s.Customer)
			}
			x.Where = append(x.Where, y)
		}
		out = append(out, x)
	}
	return c.JSON(http.StatusOK, out)
}

// apiResult takes the result of a tester or another system.
func (h *handler) apiResult(c *web.Ctx) error {
	var in struct {
		Serial    string   `json:"serial"`
		Step      int      `json:"step"`
		Value     *float64 `json:"value"`
		Passed    *bool    `json:"passed"`
		Scan      string   `json:"scan"`
		Equipment string   `json:"equipment"`
		Note      string   `json:"note"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if len(in.Note) > 500 || len(in.Scan) > 200 {
		return fault.Invalid("", "Note or scan is too long.")
	}
	id, err := h.svc.FindOrder(c.R.PathValue("number"))
	if err != nil {
		return err
	}
	v, err := h.svc.Order(c.Actor(), id, 0)
	if err != nil {
		return err
	}
	r := domain.Result{Order: id, Scan: in.Scan, Note: in.Note}
	var step domain.Step
	for _, s := range v.Steps {
		if s.Position == in.Step {
			step = s
		}
	}
	if step.ID == 0 {
		return fault.Invalid("step", "Step %d is not part of this record.", in.Step)
	}
	r.Step = step.ID
	if !step.Once {
		for _, u := range v.Units {
			if u.Unit.Serial == in.Serial {
				r.Unit = u.Unit.ID
			}
		}
		if r.Unit == 0 {
			return fault.Invalid("serial", "This serial number is not part of the record.")
		}
	}
	switch step.Kind {
	case domain.KindMeasure:
		if in.Value == nil {
			return fault.Invalid("value", "Give the measured value.")
		}
		r.Value = *in.Value
	case domain.KindCheck:
		if in.Passed == nil {
			return fault.Invalid("passed", "Give passed as true or false.")
		}
		r.Pass = *in.Passed
	}
	if r.Equipment, err = h.svc.FindEquipment(in.Equipment); err != nil {
		return err
	}
	e, n, err := h.svc.Record(c.Actor(), r)
	if err != nil {
		return err
	}
	out := struct {
		Passed bool   `json:"passed"`
		NC     string `json:"nonconformance,omitempty"`
	}{Passed: e.Pass}
	if n.ID != 0 {
		out.NC = n.Ref()
	}
	return c.JSON(http.StatusCreated, out)
}

func (h *handler) apiReceive(c *web.Ctx) error {
	var in struct {
		Part        string  `json:"part"`
		Lot         string  `json:"lot"`
		Supplier    string  `json:"supplier"`
		Certificate string  `json:"certificate"`
		Quantity    float64 `json:"quantity"`
		Expires     string  `json:"expires"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	l := domain.Lot{Part: in.Part, Code: in.Lot, Supplier: in.Supplier, Certificate: in.Certificate, Quantity: in.Quantity}
	if in.Part == "" || in.Lot == "" || in.Supplier == "" || len(in.Part) > 40 || len(in.Lot) > 60 || len(in.Supplier) > 100 || len(in.Certificate) > 100 || in.Quantity <= 0 || in.Quantity > 1e9 {
		return fault.Invalid("", "Give part, lot, supplier and a quantity above 0.")
	}
	if in.Expires != "" {
		var ok bool
		if l.Expires, ok = domain.ParseDay(in.Expires); !ok {
			return fault.Invalid("expires", "Write the day as YYYY-MM-DD.")
		}
	}
	l, created, err := h.svc.ReceiveLot(c.Actor(), l)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	return c.JSON(status, apiLot{Part: l.Part, Lot: l.Code, State: l.State, Quantity: l.Quantity, Left: l.Quantity, Expires: l.Expires, Created: created})
}
