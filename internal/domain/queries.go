package domain

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"

	"zenvosoft.com/medical-device-history-record-app/internal/platform/audit"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/store"
)

// OrderRow is an order in a list.
type OrderRow struct {
	Order    Order
	Device   Device
	Revision int
	Done     int
	All      int
	Good     int
	Held     int // open nonconformances
	Ready    bool
}

// Percent is finished steps ÷ planned steps × 100, rounded down.
func (r OrderRow) Percent() int { return r.Done * 100 / max(1, r.All) }

func (b *book) row() OrderRow {
	r := OrderRow{Order: b.Order, Device: b.Device, Revision: b.Master.Revision, Good: b.good()}
	r.Done, r.All = b.progress()
	for _, n := range b.NCs {
		if n.Open() {
			r.Held++
		}
	}
	r.Ready = b.Order.Open() && len(b.gaps()) == 0
	return r
}

// Orders lists history records, newest first. ready selects those that wait
// for release.
func (s *Service) Orders(search, state string) ([]OrderRow, error) {
	var out []OrderRow
	search = strings.ToLower(search)
	err := s.db.View(func(tx *store.Tx) error {
		for _, o := range s.orders.List(tx, nil) {
			if (state != "" && state != "ready" && o.State != state) || (state == "ready" && !o.Open()) ||
				!strings.Contains(strings.ToLower(o.Number+" "+o.LotCode+" "+o.Product.Title()+" "+o.Note), search) {
				continue
			}
			b, err := s.book(tx, o.ID)
			if err != nil {
				return err
			}
			if r := b.row(); state != "ready" || r.Ready {
				out = append(out, r)
			}
		}
		return nil
	})
	slices.Reverse(out)
	return out, err
}

// Overview is the start page.
type Overview struct {
	Open       []OrderRow
	Ready      int
	NCs        []NCRow // open ones
	Second     int     // steps that wait for a second person
	Waiting    int     // component lots to inspect
	Expiring   []LotRow
	Calibrate  []Equipment
	Released30 int // devices released in the last 30 days
	Empty      bool
}

// Overview collects what needs attention.
func (s *Service) Overview() (Overview, error) {
	var v Overview
	today := Today()
	err := s.db.View(func(tx *store.Tx) error {
		soon := today.Add(s.rules(tx).WarnDays)
		v.Empty = s.orders.Count(tx, nil) == 0
		for _, o := range s.orders.List(tx, nil) {
			if o.State == OrderReleased && DayOf(o.ClosedAt) > today.Add(-30) {
				v.Released30 += o.Good
			}
			if !o.Open() {
				continue
			}
			b, err := s.book(tx, o.ID)
			if err != nil {
				return err
			}
			r := b.row()
			if r.Ready {
				v.Ready++
			}
			v.Open = append(v.Open, r)
			for _, e := range b.Entries {
				if st, _ := b.step(e.StepID); st.Second && e.SecondBy == "" && e.VoidBy == "" && (e.Pass || e.Concession != 0) {
					v.Second++
				}
			}
			for _, n := range b.NCs {
				if n.Open() {
					v.NCs = append(v.NCs, b.ncRow(n))
				}
			}
		}
		for _, l := range s.lots.List(tx, nil) {
			if l.State == LotWaiting {
				v.Waiting++
			}
			if left := s.left(tx, l); l.State == LotAccepted && l.Expires != "" && l.Expires <= soon && left > tiny {
				v.Expiring = append(v.Expiring, LotRow{l, left})
			}
		}
		v.Calibrate = s.equipment.List(tx, func(e Equipment) bool { return e.Active && e.Due != "" && e.Due <= soon })
		return nil
	})
	slices.SortFunc(v.Expiring, func(a, b LotRow) int { return strings.Compare(string(a.Lot.Expires), string(b.Lot.Expires)) })
	slices.SortFunc(v.Calibrate, func(a, b Equipment) int { return strings.Compare(string(a.Due), string(b.Due)) })
	return v, err
}

// EntryRow is an entry with its step and device.
type EntryRow struct {
	Entry     Entry
	Step      Step
	Unit      Unit
	Equipment Equipment
}

// Result is the result in words.
func (r EntryRow) Result() string {
	switch r.Step.Kind {
	case KindMeasure:
		return strings.TrimSpace(Number(r.Entry.Value) + " " + r.Step.Unit)
	case KindCheck:
		if r.Entry.Pass {
			return "Passed"
		}
		return "Failed"
	case KindLabel:
		return "Label matches"
	}
	return "Done"
}

// NeedsSecond reports whether a second person still has to check.
func (r EntryRow) NeedsSecond() bool {
	return r.Step.Second && r.Entry.SecondBy == "" && r.Entry.VoidBy == "" && (r.Entry.Pass || r.Entry.Concession != 0)
}

// UseRow is a built-in component with its lot.
type UseRow struct {
	Use       Use
	Component Component
	Lot       Lot
	Unit      Unit
}

// NCRow is a nonconformance with its order.
type NCRow struct {
	NC    NC
	Order Order
	Unit  Unit
	From  Step
}

func (b *book) ncRow(n NC) NCRow {
	u, _ := b.unit(n.UnitID)
	from, _ := b.step(n.FromStep)
	return NCRow{n, b.Order, u, from}
}

// NeedRow is a component with what is still missing.
type NeedRow struct {
	Component Component
	Step      Step
	Need      float64
	Missing   float64
	Lots      []LotRow // that can be built in
}

// UnitRow is a device with its state.
type UnitRow struct {
	Unit     Unit
	Next     Step
	Finished bool
	Held     NC
	Shipment Shipment
}

// WorkPlace is a device or the order with the step that comes next.
type WorkPlace struct {
	Step  Step
	Has   bool   // a step is left
	Entry Entry  // recorded, but not finished
	Why   string // why it cannot be signed now
}

// OrderView is the page and the printed record of an order. With a unit it
// shows only what belongs to that device.
type OrderView struct {
	OrderRow
	Master    Master
	Unit      Unit // chosen device
	Chosen    bool
	Units     []UnitRow
	Steps     []Step
	Entries   []EntryRow
	Uses      []UseRow
	Needs     []NeedRow
	NCs       []NCRow
	Files     []Attachment
	Addenda   []Addendum
	Shipments []ShipmentRow
	Gaps      []string
	Now       WorkPlace
	Equipment []Equipment // that can be used today
	Label     string
	UDI       string
	Expected  string
	Left      int // released pieces not shipped
	Unchanged bool
	Worked    bool // the viewer took part
	Settings  Settings
	History   []audit.Entry
}

// Order loads a history record. unit 0 shows the whole order.
func (s *Service) Order(viewer string, id, unit int64) (OrderView, error) {
	var v OrderView
	err := s.db.View(func(tx *store.Tx) error {
		b, err := s.book(tx, id)
		if err != nil {
			return err
		}
		v.OrderRow, v.Master, v.Steps, v.Gaps, v.Settings = b.row(), b.Master, b.Steps, b.gaps(), s.rules(tx)
		v.Worked = b.worked(viewer)
		target := unit
		if !b.Device.Serial() {
			target = b.Units[0].ID // the order page of a lot is its work place
		}
		if target != 0 {
			var ok bool
			if v.Unit, ok = b.unit(target); !ok {
				return store.ErrNotFound
			}
			v.Chosen = unit != 0
			v.UDI, v.Expected = UDI(b.Device, b.Order, v.Unit), expectedScan(b.Device, b.Order, v.Unit)
			v.Label = LabelText(b.Device, b.Order, v.Unit, b.Order.Maker)
		}
		// What was done once for all devices belongs to the record of a scrapped
		// device only as long as it was still in the order.
		var end time.Time
		if unit != 0 && v.Unit.Scrapped {
			for _, n := range b.NCs {
				if n.UnitID == unit && n.Decision == DecideScrap {
					end = n.DecidedAt
				}
			}
		}
		mine := func(u int64) bool { return unit == 0 || u == 0 || u == unit }
		during := func(u int64, at time.Time) bool { return mine(u) && (u != 0 || end.IsZero() || !at.After(end)) }
		for _, u := range b.Units {
			r := UnitRow{Unit: u}
			next, open := b.next(u.ID)
			r.Next, r.Finished = next, !open
			for _, n := range b.NCs {
				if n.Open() && n.UnitID == u.ID {
					r.Held = n
				}
			}
			r.Shipment, _ = s.shipments.First(tx, func(x Shipment) bool { return x.UnitID == u.ID })
			v.Units = append(v.Units, r)
		}
		for _, e := range b.Entries {
			if !during(e.UnitID, e.CreatedAt) {
				continue
			}
			r := EntryRow{Entry: e}
			r.Step, _ = b.step(e.StepID)
			r.Unit, _ = b.unit(e.UnitID)
			if e.EquipmentID != 0 {
				if r.Equipment, err = s.equipment.Get(tx, e.EquipmentID); err != nil {
					return err
				}
			}
			v.Entries = append(v.Entries, r)
		}
		for _, x := range b.Uses {
			if !mine(x.UnitID) {
				continue
			}
			r := UseRow{Use: x}
			for _, c := range b.Components {
				if c.ID == x.ComponentID {
					r.Component = c
				}
			}
			r.Unit, _ = b.unit(x.UnitID)
			if r.Lot, err = s.lots.Get(tx, x.LotID); err != nil {
				return err
			}
			v.Uses = append(v.Uses, r)
		}
		for _, n := range b.NCs {
			if during(n.UnitID, n.CreatedAt) {
				v.NCs = append(v.NCs, b.ncRow(n))
			}
		}
		if target != 0 && b.Order.Open() && !v.Unit.Scrapped {
			for _, c := range b.Components {
				r := NeedRow{Component: c, Need: b.need(c), Missing: b.missing(c, target)}
				r.Step, _ = b.step(c.StepID)
				if r.Missing > 0 {
					for _, l := range s.lots.List(tx, func(l Lot) bool { return same(l.Part, c.Part) }) {
						if lr := (LotRow{l, s.left(tx, l)}); lr.Usable() {
							r.Lots = append(r.Lots, lr)
						}
					}
				}
				v.Needs = append(v.Needs, r)
			}
			slices.SortStableFunc(v.Needs, func(x, y NeedRow) int { return cmp.Compare(x.Step.Position, y.Step.Position) })
		}
		if b.Order.Open() {
			st, has := b.nextOnce()
			if target != 0 {
				st, has = b.next(target)
			}
			at := target
			if st.Once {
				at = 0
			}
			v.Now = WorkPlace{Step: st, Has: has && !v.Unit.Scrapped}
			if e, ok := b.entry(st, at); has && ok {
				v.Now.Entry = e
			}
			if has {
				if err := b.ready(st, at); err != nil {
					v.Now.Why = err.Error()
				}
			}
			v.Equipment = s.equipment.List(tx, func(e Equipment) bool { return e.Active && !e.Overdue(Today()) })
		}
		v.Files = s.files(tx, id)
		v.Unchanged = b.Order.Sum != "" && b.Order.Sum == b.sum(v.Files)
		v.Addenda = s.addenda.List(tx, func(x Addendum) bool { return x.OrderID == id })
		for _, x := range s.shipments.List(tx, func(x Shipment) bool { return x.OrderID == id && mine(x.UnitID) }) {
			u, _ := b.unit(x.UnitID)
			v.Shipments = append(v.Shipments, ShipmentRow{x, b.Order, u})
		}
		if b.Order.State == OrderReleased {
			v.Left = b.Order.Good - s.shipped(tx, id)
		}
		if unit == 0 {
			v.History = s.log.For(tx, "order", id)
		}
		return nil
	})
	return v, err
}

// UnitOrder returns the order of a unit.
func (s *Service) UnitOrder(unit int64) (int64, error) {
	var u Unit
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		u, err = s.units.Get(tx, unit)
		return err
	})
	return u.OrderID, err
}

// ShipmentRow is a shipment with its order.
type ShipmentRow struct {
	Shipment Shipment
	Order    Order
	Unit     Unit
}

// Shipments lists shipments, newest first.
func (s *Service) Shipments(search string) ([]ShipmentRow, error) {
	var out []ShipmentRow
	search = strings.ToLower(search)
	err := s.db.View(func(tx *store.Tx) error {
		for _, x := range s.shipments.List(tx, nil) {
			o, err := s.orders.Get(tx, x.OrderID)
			if err != nil {
				return err
			}
			u, err := s.units.Get(tx, x.UnitID)
			if err != nil {
				return err
			}
			if strings.Contains(strings.ToLower(strings.Join([]string{x.Customer, x.Reference, o.LotCode, o.Number, u.Serial, o.Product.Title()}, " ")), search) {
				out = append(out, ShipmentRow{x, o, u})
			}
		}
		return nil
	})
	slices.Reverse(out)
	return out, err
}

// NCs lists nonconformances: open ones first, then the newest.
func (s *Service) NCs(search, state string) ([]NCRow, error) {
	var out []NCRow
	search = strings.ToLower(search)
	err := s.db.View(func(tx *store.Tx) error {
		books := map[int64]*book{}
		for _, n := range s.ncs.List(tx, nil) {
			if (state == "open" && !n.Open()) || (state != "" && state != "open" && n.Decision != state) {
				continue
			}
			b := books[n.OrderID]
			if b == nil {
				var err error
				if b, err = s.book(tx, n.OrderID); err != nil {
					return err
				}
				books[n.OrderID] = b
			}
			r := b.ncRow(n)
			if strings.Contains(strings.ToLower(n.Ref()+" "+n.Text+" "+r.Order.Number+" "+r.Order.LotCode+" "+r.Unit.Serial+" "+r.Order.Product.Title()), search) {
				out = append(out, r)
			}
		}
		return nil
	})
	slices.SortFunc(out, func(a, b NCRow) int {
		if a.NC.Open() != b.NC.Open() {
			if a.NC.Open() {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.NC.ID, a.NC.ID)
	})
	return out, err
}

// NCView is the page of a nonconformance.
type NCView struct {
	NCRow
	Steps    []Step
	Serial   bool
	Good     int
	Password bool
}

// NC loads the page of a nonconformance.
func (s *Service) NC(id int64) (NCView, error) {
	var v NCView
	err := s.db.View(func(tx *store.Tx) error {
		n, err := s.ncs.Get(tx, id)
		if err != nil {
			return err
		}
		b, err := s.book(tx, n.OrderID)
		if err != nil {
			return err
		}
		v = NCView{b.ncRow(n), b.Steps, b.Device.Serial(), b.good(), s.rules(tx).Password}
		return nil
	})
	return v, err
}

// Found is the answer of a trace.
type Found struct {
	Units     []Place
	Lots      []LotRow
	Equipment []Equipment
	Shipments []ShipmentRow
}

// Trace finds devices, component lots, equipment and shipments. A scanned UDI
// is understood as well.
func (s *Service) Trace(q string) (Found, error) {
	var out Found
	text, scan := strings.ToLower(strings.TrimSpace(q)), scanned(q)
	if text == "" {
		return out, nil
	}
	has := func(parts ...string) bool {
		return slices.ContainsFunc(parts, func(p string) bool { return p != "" && strings.Contains(strings.ToLower(p), text) })
	}
	err := s.db.View(func(tx *store.Tx) error {
		units := map[int64][]Unit{}
		for _, u := range s.units.List(tx, nil) {
			units[u.OrderID] = append(units[u.OrderID], u)
		}
		for _, o := range s.orders.List(tx, nil) {
			whole := has(o.Number, o.LotCode)
			for _, u := range units[o.ID] {
				if !whole && !has(u.Serial) && scan != scanned(UDI(o.Product, o, u)) {
					continue
				}
				p, err := s.place(tx, o.ID, u.ID)
				if err != nil {
					return err
				}
				out.Units = append(out.Units, p)
			}
		}
		// Component lots and serial numbers of parts lead to the devices that
		// hold them.
		lots := map[int64]bool{}
		for _, l := range s.lots.List(tx, func(l Lot) bool { return has(l.Code, l.Part, l.Certificate) }) {
			out.Lots = append(out.Lots, LotRow{l, s.left(tx, l)})
			lots[l.ID] = true
		}
		for _, x := range s.uses.List(tx, func(x Use) bool { return has(x.PartSerial) || lots[x.LotID] }) {
			p, err := s.place(tx, x.OrderID, x.UnitID)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(out.Units, func(y Place) bool { return y.Unit.ID == x.UnitID }) {
				p.Removed = x.OutBy != ""
				out.Units = append(out.Units, p)
			}
		}
		out.Equipment = s.equipment.List(tx, func(e Equipment) bool { return has(e.Code, e.Name) })
		return nil
	})
	if err != nil {
		return out, err
	}
	out.Shipments, err = s.Shipments(q)
	return out, err
}

// StepStat are the results of one step in a period.
type StepStat struct {
	Device  Device
	Step    Step
	Entries int
	Failed  int
	Values  int
	Mean    float64
	Spread  float64 // standard deviation of the sample
	Low     float64
	High    float64
	Cpk     float64
	HasCpk  bool
}

// FailRate is failed ÷ recorded × 100.
func (x StepStat) FailRate() float64 { return float64(x.Failed) / float64(max(1, x.Entries)) * 100 }

// statistics fills mean, standard deviation (n−1) and Cpk = distance from the
// mean to the nearer limit ÷ 3 standard deviations.
func (x *StepStat) statistics(values []float64) {
	x.Values = len(values)
	if len(values) == 0 {
		return
	}
	x.Low, x.High = slices.Min(values), slices.Max(values)
	for _, v := range values {
		x.Mean += v / float64(len(values))
	}
	if len(values) < 2 {
		return
	}
	sum := 0.0
	for _, v := range values {
		sum += (v - x.Mean) * (v - x.Mean)
	}
	x.Spread = math.Sqrt(sum / float64(len(values)-1))
	if x.Spread < tiny {
		return
	}
	room := math.Inf(1)
	if x.Step.HasMin {
		room = min(room, x.Mean-x.Step.Min)
	}
	if x.Step.HasMax {
		room = min(room, x.Step.Max-x.Mean)
	}
	x.Cpk, x.HasCpk = room/(3*x.Spread), !math.IsInf(room, 0)
}

// DeviceStat is the yield of a device.
type DeviceStat struct {
	Device   Device
	Orders   int
	Planned  int
	Good     int
	First    int // finished without any nonconformance
	Measured int // devices the first pass counts from
}

// Yield is released ÷ planned × 100.
func (x DeviceStat) Yield() float64 { return float64(x.Good) / float64(max(1, x.Planned)) * 100 }

// FirstPass is without nonconformance ÷ made × 100, for devices with serial
// numbers.
func (x DeviceStat) FirstPass() float64 {
	return float64(x.First) / float64(max(1, x.Measured)) * 100
}

// Report is the analysis of a period.
type Report struct {
	Devices   []DeviceStat
	Steps     []StepStat // most failures first
	Decisions map[string]int
	NCs       int
	DecideAvg float64 // hours from report to decision
	Decided   int
	Released  int
	Rejected  int
}

// Report analyses orders closed and results recorded in a period, both days
// included. Results taken back as wrong entries do not count.
func (s *Service) Report(from, to Day) (Report, error) {
	r := Report{Decisions: map[string]int{}}
	in := func(d Day) bool { return d >= from && d <= to }
	err := s.db.View(func(tx *store.Tx) error {
		devices, steps, values := map[int64]*DeviceStat{}, map[int64]*StepStat{}, map[int64][]float64{}
		mistakes := map[int64]bool{}
		for _, n := range s.ncs.List(tx, nil) {
			if n.Decision == DecideMistake {
				mistakes[n.EntryID] = true
			}
			if in(DayOf(n.CreatedAt)) {
				r.NCs++
				r.Decisions[n.Decision]++
				if !n.Open() {
					r.Decided++
					r.DecideAvg += n.DecidedAt.Sub(n.CreatedAt).Hours()
				}
			}
		}
		for _, o := range s.orders.List(tx, nil) {
			b, err := s.book(tx, o.ID)
			if err != nil {
				return err
			}
			for _, e := range b.Entries {
				rework := strings.HasPrefix(e.VoidReason, "Rework")
				if !in(DayOf(e.CreatedAt)) || mistakes[e.ID] || (e.VoidBy != "" && !rework) {
					continue
				}
				st, _ := b.step(e.StepID)
				x := steps[st.ID]
				if x == nil {
					x = &StepStat{Device: o.Product, Step: st}
					steps[st.ID] = x
				}
				x.Entries++
				if !e.Pass {
					x.Failed++
				}
				if st.Kind == KindMeasure {
					values[st.ID] = append(values[st.ID], e.Value)
				}
			}
			if o.Open() || !in(DayOf(o.ClosedAt)) {
				continue
			}
			d := devices[o.DeviceID]
			if d == nil {
				d = &DeviceStat{Device: o.Product}
				devices[o.DeviceID] = d
			}
			d.Orders++
			d.Planned += o.Quantity
			d.Good += o.Good
			r.Released += o.Good
			if o.State == OrderRejected {
				r.Rejected++
			}
			if b.Device.Serial() {
				for _, u := range b.Units {
					d.Measured++
					if !slices.ContainsFunc(b.NCs, func(n NC) bool { return n.UnitID == u.ID && n.Decision != DecideMistake }) {
						d.First++
					}
				}
			}
		}
		for id, x := range steps {
			x.statistics(values[id])
			r.Steps = append(r.Steps, *x)
		}
		for _, x := range devices {
			r.Devices = append(r.Devices, *x)
		}
		return nil
	})
	if r.Decided > 0 {
		r.DecideAvg /= float64(r.Decided)
	}
	slices.SortFunc(r.Devices, func(a, b DeviceStat) int { return strings.Compare(a.Device.Ref, b.Device.Ref) })
	slices.SortFunc(r.Steps, func(a, b StepStat) int {
		return cmp.Or(cmp.Compare(b.Failed, a.Failed), strings.Compare(a.Device.Ref, b.Device.Ref), cmp.Compare(a.Step.Position, b.Step.Position), cmp.Compare(a.Step.ID, b.Step.ID))
	})
	return r, err
}

// FindOrder returns the ID of an order by its number.
func (s *Service) FindOrder(number string) (int64, error) {
	var id int64
	err := s.db.View(func(tx *store.Tx) error {
		o, ok := s.orders.First(tx, func(o Order) bool { return same(o.Number, number) })
		if !ok {
			return store.ErrNotFound
		}
		id = o.ID
		return nil
	})
	return id, err
}

// FindUnit returns order and unit of a serial number.
func (s *Service) FindUnit(serial string) (Unit, error) {
	var u Unit
	err := s.db.View(func(tx *store.Tx) error {
		var ok bool
		if u, ok = s.units.First(tx, func(x Unit) bool { return x.Serial != "" && same(x.Serial, serial) }); !ok {
			return store.ErrNotFound
		}
		return nil
	})
	return u, err
}

// FindEquipment returns the ID of equipment by its code, or 0.
func (s *Service) FindEquipment(code string) (int64, error) {
	list, err := s.EquipmentList()
	for _, e := range list {
		if code != "" && same(e.Code, code) {
			return e.ID, err
		}
	}
	return 0, err
}
