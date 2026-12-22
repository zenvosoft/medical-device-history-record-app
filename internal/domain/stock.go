package domain

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"zenvosoft.com/medical-device-history-record-app/internal/platform/audit"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/fault"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/store"
)

// SaveLot receives a component lot or changes one that waits for inspection.
func (s *Service) SaveLot(actor string, l Lot) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error { return s.saveLot(tx, actor, &l) })
	return l.ID, err
}

func (s *Service) saveLot(tx *store.Tx, actor string, l *Lot) error {
	if _, dup := s.lots.First(tx, func(x Lot) bool { return x.ID != l.ID && same(x.Part, l.Part) && same(x.Code, l.Code) }); dup {
		return fault.Invalid("code", "%s already exists.", l.Title())
	}
	action := "changed"
	var err error
	if l.ID == 0 {
		action, l.State = "received", LotWaiting
		err = s.lots.Insert(tx, l)
	} else {
		old, gerr := s.lots.Get(tx, l.ID)
		if gerr != nil {
			return gerr
		}
		if old.State != LotWaiting {
			return fault.Invalid("", "This lot is %s and cannot be changed.", old.State)
		}
		l.Meta, l.State = old.Meta, old.State
		err = s.lots.Update(tx, l)
	}
	if err != nil {
		return err
	}
	return s.log.Add(tx, actor, action, "lot", l.ID, fmt.Sprintf("%s, %s pieces from %s, expires %s, certificate %s", l.Title(), Number(l.Quantity), l.Supplier, cmp.Or(string(l.Expires), "never"), l.Certificate))
}

// ReceiveLot is SaveLot for other systems: the same message sent twice is
// stored once.
func (s *Service) ReceiveLot(actor string, l Lot) (Lot, bool, error) {
	created := true
	err := s.db.Update(func(tx *store.Tx) error {
		old, ok := s.lots.First(tx, func(x Lot) bool { return same(x.Part, l.Part) && same(x.Code, l.Code) })
		if !ok {
			return s.saveLot(tx, actor, &l)
		}
		if old.Supplier != l.Supplier || old.Quantity != l.Quantity || old.Expires != l.Expires || old.Certificate != l.Certificate {
			return fault.Invalid("", "%s already exists with other data.", old.Title())
		}
		l, created = old, false
		return nil
	})
	return l, created, err
}

// DecideLot accepts or rejects a lot. An accepted lot can be rejected later,
// for example after a warning of the supplier.
func (s *Service) DecideLot(actor string, id int64, state, note string) error {
	if state != LotAccepted && state != LotRejected {
		return fault.Invalid("", "Choose accept or reject.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.lots.Get(tx, id)
		if err != nil {
			return err
		}
		if l.State == state || l.State == LotRejected {
			return fault.Invalid("", "This lot is already %s.", l.State)
		}
		if state == LotRejected && note == "" {
			return fault.Invalid("", "Write why the lot is rejected.")
		}
		l.State, l.DecidedBy, l.Note = state, actor, note
		if err := s.lots.Update(tx, &l); err != nil {
			return err
		}
		return s.log.Add(tx, actor, state, "lot", id, note)
	})
}

// left is the quantity of a lot that is not built in or used up.
func (s *Service) left(tx *store.Tx, l Lot) float64 {
	n := l.Quantity
	for _, u := range s.uses.List(tx, func(u Use) bool { return u.LotID == l.ID && !u.Back }) {
		n -= u.Quantity
	}
	return max(0, n)
}

// LotRow is a lot in a list.
type LotRow struct {
	Lot  Lot
	Left float64
}

// Usable reports whether the lot can be built in today.
func (r LotRow) Usable() bool {
	return r.Lot.State == LotAccepted && !r.Lot.Expired(Today()) && r.Left > tiny
}

// Lots lists component lots, newest first.
func (s *Service) Lots(search, state string) ([]LotRow, error) {
	var out []LotRow
	search = strings.ToLower(search)
	err := s.db.View(func(tx *store.Tx) error {
		for _, l := range s.lots.List(tx, nil) {
			if (state != "" && l.State != state) || !strings.Contains(strings.ToLower(l.Title()+" "+l.Supplier+" "+l.Certificate), search) {
				continue
			}
			out = append(out, LotRow{l, s.left(tx, l)})
		}
		return nil
	})
	slices.Reverse(out)
	return out, err
}

// LotView is the page of a lot: where it was built in and who received it.
type LotView struct {
	LotRow
	Where   []Place
	History []audit.Entry
}

// Place is a device or lot with what happened to it.
type Place struct {
	Order    Order
	Device   Device
	Unit     Unit
	Quantity float64
	Removed  bool // the component was taken out again
	Shipped  []Shipment
}

// Status tells where the device is.
func (p Place) Status() string {
	switch {
	case p.Unit.Scrapped:
		return "Scrapped"
	case p.Order.State == OrderRejected:
		return "Rejected"
	case p.Order.Open():
		return "In production"
	case len(p.Shipped) == 0:
		return "Released, in stock"
	case p.Shipped[len(p.Shipped)-1].Returned != "":
		return "Returned"
	}
	return "Shipped"
}

func (s *Service) place(tx *store.Tx, order, unit int64) (Place, error) {
	o, err := s.orders.Get(tx, order)
	if err != nil {
		return Place{}, err
	}
	p := Place{Order: o, Device: o.Product}
	if unit != 0 {
		if p.Unit, err = s.units.Get(tx, unit); err != nil {
			return p, err
		}
	}
	p.Shipped = s.shipments.List(tx, func(x Shipment) bool { return x.OrderID == order && (x.UnitID == unit || unit == 0) })
	return p, nil
}

// Lot loads the page of a component lot.
func (s *Service) Lot(id int64) (LotView, error) {
	var v LotView
	err := s.db.View(func(tx *store.Tx) error {
		l, err := s.lots.Get(tx, id)
		if err != nil {
			return err
		}
		v.LotRow = LotRow{l, s.left(tx, l)}
		for _, u := range s.uses.List(tx, func(u Use) bool { return u.LotID == id }) {
			p, err := s.place(tx, u.OrderID, u.UnitID)
			if err != nil {
				return err
			}
			p.Quantity, p.Removed = u.Quantity, u.OutBy != ""
			v.Where = append(v.Where, p)
		}
		v.History = s.log.For(tx, "lot", id)
		return nil
	})
	return v, err
}

// SaveEquipment adds or changes equipment. A new calibration is entered the
// same way.
func (s *Service) SaveEquipment(actor string, e Equipment) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.equipment.First(tx, func(x Equipment) bool { return x.ID != e.ID && same(x.Code, e.Code) }); dup {
			return fault.Invalid("code", "%s already exists.", e.Code)
		}
		action := "changed"
		var err error
		if e.ID == 0 {
			action, e.Active = "created", true
			err = s.equipment.Insert(tx, &e)
		} else {
			old, gerr := s.equipment.Get(tx, e.ID)
			if gerr != nil {
				return gerr
			}
			e.Meta = old.Meta
			err = s.equipment.Update(tx, &e)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, action, "equipment", e.ID, fmt.Sprintf("%s, calibrated until %s, report %s, in use: %t", e.Title(), cmp.Or(string(e.Due), "not needed"), e.Report, e.Active))
	})
	return e.ID, err
}

// EquipmentList lists equipment by code.
func (s *Service) EquipmentList() ([]Equipment, error) {
	var out []Equipment
	err := s.db.View(func(tx *store.Tx) error {
		out = s.equipment.List(tx, nil)
		return nil
	})
	slices.SortFunc(out, func(a, b Equipment) int { return strings.Compare(a.Code, b.Code) })
	return out, err
}

// EquipmentView is the page of equipment with the results made with it.
type EquipmentView struct {
	Equipment Equipment
	Entries   []EquipmentUse // newest first
	History   []audit.Entry
}

// EquipmentUse is one result with its device.
type EquipmentUse struct {
	Entry Entry
	Step  Step
	Place Place
}

// EquipmentDetail loads the page of equipment. from limits the results to
// those since a day, for example the last good calibration.
func (s *Service) EquipmentDetail(id int64, from Day) (EquipmentView, error) {
	var v EquipmentView
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		if v.Equipment, err = s.equipment.Get(tx, id); err != nil {
			return err
		}
		for _, e := range s.entries.List(tx, func(e Entry) bool { return e.EquipmentID == id && DayOf(e.CreatedAt) >= from }) {
			st, err := s.steps.Get(tx, e.StepID)
			if err != nil {
				return err
			}
			p, err := s.place(tx, e.OrderID, e.UnitID)
			if err != nil {
				return err
			}
			v.Entries = append(v.Entries, EquipmentUse{e, st, p})
		}
		slices.Reverse(v.Entries)
		v.History = s.log.For(tx, "equipment", id)
		return nil
	})
	return v, err
}
