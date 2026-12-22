package domain

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"zenvosoft.com/medical-device-history-record-app/internal/platform/fault"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/store"
)

const maxUnits = 500 // devices with own numbers in one order

func (s *Service) book(tx *store.Tx, order int64) (*book, error) {
	o, err := s.orders.Get(tx, order)
	if err != nil {
		return nil, err
	}
	b := &book{Order: o, Device: o.Product}
	if b.Master, err = s.masters.Get(tx, o.MasterID); err != nil {
		return nil, err
	}
	b.Steps = s.steps.List(tx, func(x Step) bool { return x.MasterID == o.MasterID })
	slices.SortFunc(b.Steps, byPosition)
	b.Components = s.components.List(tx, func(x Component) bool { return x.MasterID == o.MasterID })
	b.Units = s.units.List(tx, func(x Unit) bool { return x.OrderID == order })
	b.Entries = s.entries.List(tx, func(x Entry) bool { return x.OrderID == order })
	b.Uses = s.uses.List(tx, func(x Use) bool { return x.OrderID == order })
	b.NCs = s.ncs.List(tx, func(x NC) bool { return x.OrderID == order })
	return b, nil
}

// open loads the record of an order that is still worked on.
func (s *Service) open(tx *store.Tx, order int64) (*book, error) {
	b, err := s.book(tx, order)
	if err == nil && !b.Order.Open() {
		err = fault.Invalid("", "%s is %s and no longer changes.", b.Order.Number, b.Order.State)
	}
	return b, err
}

// StartOrder opens a history record with the revision in force and gives
// serial numbers. Name, identifier and label text are kept as they are now.
func (s *Service) StartOrder(actor string, o Order) (int64, error) {
	o.LotCode = strings.ToUpper(o.LotCode)
	if !CleanCode(o.LotCode) {
		return 0, fault.Invalid("lot_code", "Use 1 to 20 capital letters, digits, hyphens, dots or slashes.")
	}
	if o.Made > Today() {
		return 0, fault.Invalid("made", "The day of production cannot be in the future.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		d, err := s.devices.Get(tx, o.DeviceID)
		if err != nil || !d.Active {
			return fault.Invalid("device_id", "Choose a device from the list.")
		}
		m := s.current(tx, d.ID)
		if m.ID == 0 {
			return fault.Invalid("device_id", "%s has no approved revision.", d.Title())
		}
		if _, dup := s.orders.First(tx, func(x Order) bool { return x.DeviceID == d.ID && x.LotCode == o.LotCode }); dup {
			return fault.Invalid("lot_code", "Lot %s of this device already exists.", o.LotCode)
		}
		if d.Serial() && o.Quantity > maxUnits {
			return fault.Invalid("quantity", "At most %d devices with serial numbers fit in one record.", maxUnits)
		}
		o.Number = fmt.Sprintf("DHR-%05d", s.orders.Count(tx, nil)+1) // orders are never deleted
		o.MasterID, o.State, o.Product, o.Maker = m.ID, OrderOpen, d, s.rules(tx).Maker
		if d.ShelfMonths > 0 {
			o.Expires = o.Made.AddMonths(d.ShelfMonths)
		}
		if err := s.orders.Insert(tx, &o); err != nil {
			return err
		}
		detail := fmt.Sprintf("%s, lot %s, %d pieces, revision %d", d.Title(), o.LotCode, o.Quantity, m.Revision)
		if !d.Serial() {
			if err := s.units.Insert(tx, &Unit{OrderID: o.ID}); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "started", "order", o.ID, detail)
		}
		first := ""
		for range o.Quantity {
			u := Unit{OrderID: o.ID}
			for u.Serial == "" {
				n := fmt.Sprintf("%s%05d", d.Prefix, d.NextSerial)
				d.NextSerial++
				if _, taken := s.units.First(tx, func(x Unit) bool { return x.Serial == n }); !taken {
					u.Serial = n
				}
			}
			if !CleanCode(u.Serial) {
				return fault.Invalid("", "The serial number %s is too long for the label.", u.Serial)
			}
			if first == "" {
				first = u.Serial
			}
			if err := s.units.Insert(tx, &u); err != nil {
				return err
			}
		}
		if err := s.devices.Update(tx, &d); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "started", "order", o.ID, detail+", serial numbers from "+first)
	})
	return o.ID, err
}

// SetNote changes the remark on an open order.
func (s *Service) SetNote(actor string, order int64, note string) error {
	return s.db.Update(func(tx *store.Tx) error {
		b, err := s.open(tx, order)
		if err != nil {
			return err
		}
		b.Order.Note = note
		if err := s.orders.Update(tx, &b.Order); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed note", "order", order, note)
	})
}

// Result is what a person or tester found at a step.
type Result struct {
	Order     int64
	Unit      int64 // 0 for a step that is done once
	Step      int64
	Value     float64
	Pass      bool
	Scan      string
	Equipment int64
	Note      string
}

// Record signs a step. A failed check or a value outside the limits opens a
// nonconformance, and the device waits for its decision.
func (s *Service) Record(actor string, r Result) (Entry, NC, error) {
	var e Entry
	var n NC
	err := s.db.Update(func(tx *store.Tx) error {
		b, err := s.open(tx, r.Order)
		if err != nil {
			return err
		}
		st, ok := b.step(r.Step)
		if !ok {
			return fault.Invalid("", "This step is not part of the order.")
		}
		if st.Once {
			r.Unit = 0
		}
		if err := b.ready(st, r.Unit); err != nil {
			return err
		}
		e = Entry{OrderID: r.Order, UnitID: r.Unit, StepID: st.ID, By: actor, Note: r.Note, Pass: true}
		u, _ := b.unit(r.Unit)
		found := ""
		switch st.Kind {
		case KindCheck:
			e.Pass = r.Pass
			found = "Check failed"
		case KindMeasure:
			if math.IsNaN(r.Value) || math.IsInf(r.Value, 0) {
				return fault.Invalid("", "Enter the measured value.")
			}
			e.Value, e.Pass = r.Value, st.within(r.Value)
			found = fmt.Sprintf("%s %s, limits %s", Number(r.Value), st.Unit, st.Limits())
		case KindLabel:
			e.Scan = scanned(r.Scan)
			if e.Scan != scanned(expectedScan(b.Device, b.Order, u)) {
				return fault.Invalid("", "The label does not match. Expected %s, read %q. Nothing was recorded. Take the label off, or report a nonconformance.", expectedScan(b.Device, b.Order, u), r.Scan)
			}
		}
		if !e.Pass && r.Note == "" {
			return fault.Invalid("", "The step did not pass (%s). Write what you found and sign again.", found)
		}
		if st.Equipment {
			q, err := s.equipment.Get(tx, r.Equipment)
			if err != nil || !q.Active {
				return fault.Invalid("", "Choose the equipment you used.")
			}
			if q.Overdue(Today()) {
				return fault.Invalid("", "The calibration of %s ended on %s.", q.Title(), q.Due.Text())
			}
			e.EquipmentID, e.Due = q.ID, q.Due
		}
		if err := s.entries.Insert(tx, &e); err != nil {
			return err
		}
		detail := st.Title() + of(u)
		if st.Kind == KindMeasure {
			detail += ": " + strings.TrimSpace(Number(e.Value)+" "+st.Unit)
		}
		if e.Pass {
			return s.log.Add(tx, actor, "signed step", "order", r.Order, detail)
		}
		if err := s.log.Add(tx, actor, "step failed", "order", r.Order, detail+". "+r.Note); err != nil {
			return err
		}
		n = NC{OrderID: r.Order, UnitID: r.Unit, EntryID: e.ID, StepID: st.ID, By: actor, Text: st.Title() + ": " + strings.TrimSpace(found) + ". " + r.Note}
		return s.openNC(tx, &n)
	})
	return e, n, err
}

// of names a device in a sentence. A lot needs no name.
func of(u Unit) string {
	if u.Serial == "" {
		return ""
	}
	return " of " + u.Serial
}

func (s *Service) openNC(tx *store.Tx, n *NC) error {
	if err := s.ncs.Insert(tx, n); err != nil {
		return err
	}
	return s.log.Add(tx, n.By, "reported "+n.Ref(), "order", n.OrderID, n.Text)
}

// ReportNC opens a nonconformance that was not found at a step.
func (s *Service) ReportNC(actor string, n NC) (NC, error) {
	n = NC{OrderID: n.OrderID, UnitID: n.UnitID, StepID: n.StepID, Text: n.Text, By: actor}
	err := s.db.Update(func(tx *store.Tx) error {
		b, err := s.open(tx, n.OrderID)
		if err != nil {
			return err
		}
		if n.UnitID != 0 {
			if u, ok := b.unit(n.UnitID); !ok || u.Scrapped {
				return fault.Invalid("", "Choose a device of this order that is not scrapped.")
			}
		} else if !b.Device.Serial() {
			n.UnitID = b.Units[0].ID
		}
		return s.openNC(tx, &n)
	})
	return n, err
}

// Second records that another person checked a step.
func (s *Service) Second(actor string, id int64) (Entry, error) {
	var e Entry
	err := s.db.Update(func(tx *store.Tx) error {
		var err error
		if e, err = s.entries.Get(tx, id); err != nil {
			return err
		}
		b, err := s.open(tx, e.OrderID)
		if err != nil {
			return err
		}
		st, _ := b.step(e.StepID)
		switch {
		case e.VoidBy != "":
			return fault.Invalid("", "This entry no longer counts.")
		case !st.Second || e.SecondBy != "":
			return fault.Invalid("", "No second signature is open at step %s.", st.Title())
		case e.By == actor:
			return fault.Invalid("", "You did this step yourself. Another person has to check it.")
		case !e.Pass && e.Concession == 0:
			return fault.Invalid("", "The step did not pass.")
		}
		e.SecondBy, e.SecondAt = actor, now()
		if err := s.entries.Update(tx, &e); err != nil {
			return err
		}
		u, _ := b.unit(e.UnitID)
		return s.log.Add(tx, actor, "checked step", "order", e.OrderID, st.Title()+of(u))
	})
	return e, err
}

// later reports whether a step after st is already recorded for a unit. For
// unit 0 all devices count.
func (b *book) later(st Step, unit int64) bool {
	return slices.ContainsFunc(b.Entries, func(e Entry) bool {
		x, _ := b.step(e.StepID)
		return e.VoidBy == "" && x.Position > st.Position && (unit == 0 || e.UnitID == 0 || e.UnitID == unit)
	})
}

// Correct takes back an entry that was made by mistake. It stays readable
// with the reason. Only the last entry of a device can be taken back.
func (s *Service) Correct(actor string, quality bool, id int64, reason string) (Entry, error) {
	var e Entry
	err := s.db.Update(func(tx *store.Tx) error {
		var err error
		if e, err = s.entries.Get(tx, id); err != nil {
			return err
		}
		b, err := s.open(tx, e.OrderID)
		if err != nil {
			return err
		}
		st, _ := b.step(e.StepID)
		switch {
		case e.VoidBy != "":
			return fault.Invalid("", "This entry no longer counts.")
		case e.By != actor && !quality:
			return fault.Invalid("", "Only %s or quality can take this entry back.", e.By)
		case !e.Pass:
			return fault.Invalid("", "A failed step is settled with the decision on its nonconformance.")
		case b.later(st, e.UnitID):
			return fault.Invalid("", "Later steps are recorded already. Report a nonconformance and decide on rework.")
		}
		if err := s.void(tx, actor, e, reason); err != nil {
			return err
		}
		u, _ := b.unit(e.UnitID)
		return s.log.Add(tx, actor, "took back step", "order", e.OrderID, st.Title()+of(u)+": "+reason)
	})
	return e, err
}

func (s *Service) void(tx *store.Tx, actor string, e Entry, reason string) error {
	e.VoidBy, e.VoidAt, e.VoidReason = actor, now(), reason
	return s.entries.Update(tx, &e)
}

// Build records a component lot in a device or lot.
func (s *Service) Build(actor string, x Use) error {
	return s.db.Update(func(tx *store.Tx) error {
		b, err := s.open(tx, x.OrderID)
		if err != nil {
			return err
		}
		if !b.Device.Serial() {
			x.UnitID = b.Units[0].ID
		}
		u, ok := b.unit(x.UnitID)
		if !ok || u.Scrapped {
			return fault.Invalid("", "Choose a device of this order that is not scrapped.")
		}
		if n, held := b.held(x.UnitID); held {
			return fault.Invalid("", "%s has to be decided first.", n.Ref())
		}
		i := slices.IndexFunc(b.Components, func(c Component) bool { return c.ID == x.ComponentID })
		if i < 0 {
			return fault.Invalid("", "This component is not part of the order.")
		}
		c := b.Components[i]
		l, err := s.lots.Get(tx, x.LotID)
		if err != nil {
			return fault.Invalid("", "Choose a component lot.")
		}
		missing := b.missing(c, x.UnitID)
		if x.Quantity == 0 {
			x.Quantity = missing
		}
		switch {
		case !same(l.Part, c.Part):
			return fault.Invalid("", "%s is not the part %s.", l.Title(), c.Part)
		case l.State != LotAccepted:
			return fault.Invalid("", "%s is not accepted for use.", l.Title())
		case l.Expired(Today()):
			return fault.Invalid("", "%s expired on %s.", l.Title(), l.Expires.Text())
		case missing <= 0:
			return fault.Invalid("", "%s is already recorded in full.", c.Part)
		case x.Quantity < 0 || x.Quantity > missing+tiny:
			return fault.Invalid("", "The quantity must be above 0 and at most %s.", Number(missing))
		case x.Quantity > s.left(tx, l)+tiny:
			return fault.Invalid("", "%s has only %s left.", l.Title(), Number(s.left(tx, l)))
		}
		x.By = actor
		if err := s.uses.Insert(tx, &x); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "built in", "order", x.OrderID, fmt.Sprintf("%s %s from %s%s %s", Number(x.Quantity), c.Unit, l.Title(), strings.Replace(of(u), " of ", " into ", 1), x.PartSerial))
	})
}

// TakeOut removes a component again. back returns it to stock; otherwise it
// is used up.
func (s *Service) TakeOut(actor string, id int64, back bool, reason string) (Use, error) {
	var x Use
	err := s.db.Update(func(tx *store.Tx) error {
		var err error
		if x, err = s.uses.Get(tx, id); err != nil {
			return err
		}
		if x.OutBy != "" {
			return fault.Invalid("", "This component is already taken out.")
		}
		if _, err := s.open(tx, x.OrderID); err != nil {
			return err
		}
		l, err := s.lots.Get(tx, x.LotID)
		if err != nil {
			return err
		}
		x.OutBy, x.OutAt, x.OutReason, x.Back = actor, now(), reason, back
		if err := s.uses.Update(tx, &x); err != nil {
			return err
		}
		where := "used up"
		if back {
			where = "back to stock"
		}
		return s.log.Add(tx, actor, "took out", "order", x.OrderID, fmt.Sprintf("%s of %s, %s: %s", Number(x.Quantity), l.Title(), where, reason))
	})
	return x, err
}

// Decision settles a nonconformance.
type Decision struct {
	ID       int64
	What     string
	FromStep int64 // for rework
	Lost     int   // scrapped pieces of a lot
	Reason   string
}

// Decide settles a nonconformance. Whoever made the result cannot decide.
//   - rework: the entries of the device from the chosen step on are void and
//     the steps are done again
//   - scrap: the device, or a number of pieces of the lot, leaves the order
//   - accept: the failed step counts as finished
//   - mistake: the entry was wrong and is made again
func (s *Service) Decide(actor string, d Decision) (NC, error) {
	var n NC
	err := s.db.Update(func(tx *store.Tx) error {
		var err error
		if n, err = s.ncs.Get(tx, d.ID); err != nil {
			return err
		}
		if !n.Open() {
			return fault.Invalid("", "%s is already decided.", n.Ref())
		}
		if n.By == actor {
			return fault.Invalid("", "You reported %s. Another person has to decide.", n.Ref())
		}
		b, err := s.open(tx, n.OrderID)
		if err != nil {
			return err
		}
		var failed Entry
		for _, e := range b.Entries {
			if e.ID == n.EntryID {
				failed = e
			}
		}
		u, _ := b.unit(n.UnitID)
		switch d.What {
		case DecideRework:
			from, ok := b.step(d.FromStep)
			if !ok {
				return fault.Invalid("from_step", "Choose the step where the rework starts.")
			}
			if st, _ := b.step(failed.StepID); failed.ID != 0 && from.Position > st.Position {
				return fault.Invalid("from_step", "Rework has to start at the failed step or before.")
			}
			if n.UnitID != 0 && b.Device.Serial() {
				for _, x := range b.Steps {
					if _, done := b.entry(x, 0); x.Once && x.Position >= from.Position && done {
						return fault.Invalid("from_step", "Step %s was done once for all devices. Report a nonconformance for the whole order to repeat it.", x.Title())
					}
				}
			}
			for _, e := range b.Entries {
				if st, _ := b.step(e.StepID); e.VoidBy == "" && st.Position >= from.Position && (n.UnitID == 0 || e.UnitID == n.UnitID) {
					if err := s.void(tx, actor, e, "Rework, "+n.Ref()); err != nil {
						return err
					}
				}
			}
			n.FromStep = from.ID
		case DecideScrap:
			if b.Device.Serial() {
				if n.UnitID == 0 {
					return fault.Invalid("what", "Scrap devices one by one: report a nonconformance for each of them.")
				}
				u.Scrapped = true
			} else {
				if d.Lost < 1 || d.Lost > b.good() {
					return fault.Invalid("lost", "Enter 1 to %d scrapped pieces.", b.good())
				}
				u.Lost += d.Lost
				u.Scrapped = u.Lost == b.Order.Quantity
				n.Lost = d.Lost
				if err := s.concede(tx, failed, n.ID); err != nil {
					return err
				}
			}
			if err := s.units.Update(tx, &u); err != nil {
				return err
			}
		case DecideAccept:
			if err := s.concede(tx, failed, n.ID); err != nil {
				return err
			}
		case DecideMistake:
			if failed.ID == 0 {
				return fault.Invalid("what", "No entry belongs to this nonconformance.")
			}
			if err := s.void(tx, actor, failed, "Wrong entry, "+n.Ref()); err != nil {
				return err
			}
		default:
			return fault.Invalid("what", "Choose a decision.")
		}
		n.Decision, n.Reason, n.DecidedBy, n.DecidedAt = d.What, d.Reason, actor, now()
		if err := s.ncs.Update(tx, &n); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "decided "+n.Ref(), "order", n.OrderID, n.DecisionText()+": "+d.Reason)
	})
	return n, err
}

// concede makes a failed entry count as finished.
func (s *Service) concede(tx *store.Tx, e Entry, nc int64) error {
	if e.ID == 0 || e.VoidBy != "" {
		return nil
	}
	e.Concession = nc
	return s.entries.Update(tx, &e)
}

func (s *Service) files(tx *store.Tx, order int64) []Attachment {
	return s.attachments.List(tx, func(a Attachment) bool { return a.OrderID == order })
}

// Release closes a complete record. The person must not have worked on it.
func (s *Service) Release(actor string, order int64, note string) error {
	return s.db.Update(func(tx *store.Tx) error {
		b, err := s.open(tx, order)
		if err != nil {
			return err
		}
		if gaps := b.gaps(); len(gaps) > 0 {
			return fault.Invalid("", "The record is not complete. %s", strings.Join(gaps, " "))
		}
		if b.worked(actor) {
			return fault.Invalid("", "You worked on this order. Another person has to release it.")
		}
		if b.Order.Expires != "" && b.Order.Expires < Today() {
			return fault.Invalid("", "The devices expired on %s.", b.Order.Expires.Text())
		}
		// A lot that was rejected after it was built in stops the release.
		for _, u := range b.Uses {
			l, err := s.lots.Get(tx, u.LotID)
			if err != nil {
				return err
			}
			unit, _ := b.unit(u.UnitID)
			if u.OutBy == "" && !unit.Scrapped && l.State == LotRejected {
				return fault.Invalid("", "%s was rejected after it was built in%s.", l.Title(), strings.Replace(of(unit), " of ", " into ", 1))
			}
		}
		for _, f := range s.files(tx, order) {
			if _, err := s.readFile(f.Sum); err != nil {
				return err
			}
		}
		o := &b.Order
		o.Sum = b.sum(s.files(tx, order))
		o.State, o.ClosedBy, o.ClosedAt, o.ClosedNote, o.Good = OrderReleased, actor, now(), note, b.good()
		if err := s.orders.Update(tx, o); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "released", "order", order, strings.TrimSpace(fmt.Sprintf("%d of %d. %s", o.Good, o.Quantity, note)))
	})
}

// RejectOrder closes an order without release.
func (s *Service) RejectOrder(actor string, order int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		b, err := s.open(tx, order)
		if err != nil {
			return err
		}
		b.Order.State, b.Order.ClosedBy, b.Order.ClosedAt, b.Order.ClosedNote = OrderRejected, actor, now(), reason
		b.Order.Sum = b.sum(s.files(tx, order))
		if err := s.orders.Update(tx, &b.Order); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "rejected", "order", order, reason)
	})
}

// AddAddendum adds a remark to a closed record.
func (s *Service) AddAddendum(actor string, order int64, text string) error {
	return s.db.Update(func(tx *store.Tx) error {
		o, err := s.orders.Get(tx, order)
		if err != nil {
			return err
		}
		if o.Open() {
			return fault.Invalid("", "The record is still open. Use the note.")
		}
		if err := s.addenda.Insert(tx, &Addendum{OrderID: order, By: actor, Text: text}); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "added remark", "order", order, text)
	})
}

// shipped is the quantity of an order that left the site.
func (s *Service) shipped(tx *store.Tx, order int64) int {
	n := 0
	for _, x := range s.shipments.List(tx, func(x Shipment) bool { return x.OrderID == order }) {
		n += x.Quantity
	}
	return n
}

// Ship sends released devices to a customer: units for devices with serial
// numbers, a quantity for lots.
func (s *Service) Ship(actor string, x Shipment, units []int64) error {
	if x.Day > Today() {
		return fault.Invalid("", "The day of the shipment cannot be in the future.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		b, err := s.book(tx, x.OrderID)
		if err != nil {
			return err
		}
		if b.Order.State != OrderReleased {
			return fault.Invalid("", "%s is not released. Its devices must not leave the site.", b.Order.Number)
		}
		if x.Day < DayOf(b.Order.ClosedAt) {
			return fault.Invalid("", "The shipment is before the release on %s.", DayOf(b.Order.ClosedAt).Text())
		}
		if b.Order.Expires != "" && b.Order.Expires < x.Day {
			return fault.Invalid("", "The devices expired on %s.", b.Order.Expires.Text())
		}
		x.By = actor
		if !b.Device.Serial() {
			if left := b.Order.Good - s.shipped(tx, x.OrderID); x.Quantity < 1 || x.Quantity > left {
				return fault.Invalid("", "%d pieces are left in stock.", left)
			}
			x.UnitID = b.Units[0].ID
			if err := s.shipments.Insert(tx, &x); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "shipped", "order", x.OrderID, fmt.Sprintf("%d pieces to %s, %s", x.Quantity, x.Customer, x.Reference))
		}
		if len(units) == 0 {
			return fault.Invalid("", "Tick the devices that are sent.")
		}
		var serials []string
		for _, id := range units {
			u, ok := b.unit(id)
			if !ok || u.Scrapped {
				return fault.Invalid("", "Choose good devices of this order.")
			}
			if _, gone := s.shipments.First(tx, func(y Shipment) bool { return y.UnitID == id }); gone {
				return fault.Invalid("", "%s was shipped already.", u.Serial)
			}
			one := x
			one.UnitID, one.Quantity = id, 1
			if err := s.shipments.Insert(tx, &one); err != nil {
				return err
			}
			serials = append(serials, u.Serial)
		}
		return s.log.Add(tx, actor, "shipped", "order", x.OrderID, fmt.Sprintf("%s to %s, %s", strings.Join(serials, ", "), x.Customer, x.Reference))
	})
}

// Return records that a shipment came back.
func (s *Service) Return(actor string, id int64, day Day, note string) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, err := s.shipments.Get(tx, id)
		if err != nil {
			return err
		}
		if x.Returned != "" {
			return fault.Invalid("", "This shipment is already returned.")
		}
		if day < x.Day || day > Today() {
			return fault.Invalid("", "The return must be between the shipment and today.")
		}
		x.Returned, x.ReturnNote = day, note
		if err := s.shipments.Update(tx, &x); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "returned", "order", x.OrderID, fmt.Sprintf("%d from %s: %s", x.Quantity, x.Customer, note))
	})
}
