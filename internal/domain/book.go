package domain

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"zenvosoft.com/medical-device-history-record-app/internal/platform/fault"
)

// book is the complete record of one order. All rules about what is done,
// what is missing and what may come next are answered from it.
type book struct {
	Order      Order
	Device     Device
	Master     Master
	Steps      []Step // by position
	Components []Component
	Units      []Unit
	Entries    []Entry
	Uses       []Use
	NCs        []NC
}

func (b *book) unit(id int64) (Unit, bool) {
	i := slices.IndexFunc(b.Units, func(u Unit) bool { return u.ID == id })
	if i < 0 {
		return Unit{}, false
	}
	return b.Units[i], true
}

func (b *book) step(id int64) (Step, bool) {
	i := slices.IndexFunc(b.Steps, func(s Step) bool { return s.ID == id })
	if i < 0 {
		return Step{}, false
	}
	return b.Steps[i], true
}

// live lists the devices that are not scrapped.
func (b *book) live() []Unit {
	var out []Unit
	for _, u := range b.Units {
		if !u.Scrapped {
			out = append(out, u)
		}
	}
	return out
}

// good is the quantity that is left.
func (b *book) good() int {
	if b.Device.Serial() {
		return len(b.live())
	}
	n := b.Order.Quantity
	for _, u := range b.Units {
		n -= u.Lost
	}
	return n
}

// entry finds the valid entry of a step. Steps done once belong to unit 0.
func (b *book) entry(s Step, unit int64) (Entry, bool) {
	if s.Once {
		unit = 0
	}
	for _, e := range b.Entries {
		if e.StepID == s.ID && e.UnitID == unit && e.VoidBy == "" {
			return e, true
		}
	}
	return Entry{}, false
}

// finished tells whether an entry completes its step: passed or accepted,
// and checked by a second person where that is asked for.
func finished(s Step, e Entry) bool {
	return (e.Pass || e.Concession != 0) && (!s.Second || e.SecondBy != "")
}

func (b *book) done(s Step, unit int64) bool {
	e, ok := b.entry(s, unit)
	return ok && finished(s, e)
}

// need is the quantity of a component for one device or the whole lot. For a
// lot it is the planned quantity, because scrapped pieces were built too.
func (b *book) need(c Component) float64 {
	if b.Device.Serial() {
		return c.PerUnit
	}
	return c.PerUnit * float64(b.Order.Quantity)
}

func (b *book) used(c Component, unit int64) float64 {
	sum := 0.0
	for _, u := range b.Uses {
		if u.ComponentID == c.ID && u.UnitID == unit && u.OutBy == "" {
			sum += u.Quantity
		}
	}
	return sum
}

const tiny = 1e-9 // sums of decimal quantities are compared with this margin

func (b *book) missing(c Component, unit int64) float64 {
	if m := b.need(c) - b.used(c, unit); m > tiny {
		return m
	}
	return 0
}

// held names an open nonconformance that stops work on a unit. Unit 0 stands
// for the order and is stopped by every open one.
func (b *book) held(unit int64) (NC, bool) {
	for _, n := range b.NCs {
		if n.Open() && (unit == 0 || n.UnitID == 0 || n.UnitID == unit) {
			return n, true
		}
	}
	return NC{}, false
}

// ready tells why a step cannot be signed now, or nil. unit is 0 for a step
// that is done once.
func (b *book) ready(s Step, unit int64) error {
	if !b.Order.Open() {
		return fault.Invalid("", "The record is closed.")
	}
	if n, ok := b.held(unit); ok {
		return fault.Invalid("", "%s has to be decided first.", n.Ref())
	}
	units := b.live()
	if !s.Once {
		u, ok := b.unit(unit)
		if !ok {
			return fault.Invalid("", "Choose a device of this order.")
		}
		if u.Scrapped {
			return fault.Invalid("", "%s is scrapped.", u.Label())
		}
		units = []Unit{u}
	}
	if _, ok := b.entry(s, unit); ok {
		return fault.Invalid("", "Step %s is already recorded.", s.Title())
	}
	for _, u := range units {
		for _, before := range b.Steps {
			if before.Position >= s.Position {
				break
			}
			if !b.done(before, u.ID) {
				return fault.Invalid("", "Step %s is not finished%s.", before.Title(), of(u))
			}
		}
		for _, c := range b.Components {
			if c.StepID == s.ID && b.missing(c, u.ID) > 0 {
				return fault.Invalid("", "Record the component %s%s first.", c.Part, of(u))
			}
		}
	}
	return nil
}

// next is the first unfinished step of a unit.
func (b *book) next(unit int64) (Step, bool) {
	for _, s := range b.Steps {
		if !b.done(s, unit) {
			return s, true
		}
	}
	return Step{}, false
}

// nextOnce is the first unfinished step that is done once for the order.
func (b *book) nextOnce() (Step, bool) {
	for _, s := range b.Steps {
		if s.Once && !b.done(s, 0) {
			return s, true
		}
	}
	return Step{}, false
}

// progress counts finished and planned steps of the devices that are left.
func (b *book) progress() (done, all int) {
	for _, s := range b.Steps {
		if s.Once {
			all++
			if b.done(s, 0) {
				done++
			}
			continue
		}
		for _, u := range b.live() {
			all++
			if b.done(s, u.ID) {
				done++
			}
		}
	}
	return done, all
}

// gaps lists everything that stands between the record and its release.
func (b *book) gaps() []string {
	var out []string
	units := b.live()
	where := func(n int, first Unit) string {
		if !b.Device.Serial() {
			return ""
		}
		if n == 1 {
			return " for " + first.Serial
		}
		return fmt.Sprintf(" for %d devices, first %s", n, first.Serial)
	}
	for _, s := range b.Steps {
		if s.Once {
			if !b.done(s, 0) {
				out = append(out, "Step "+s.Title()+" is not finished.")
			}
			continue
		}
		var first Unit
		n := 0
		for _, u := range units {
			if !b.done(s, u.ID) {
				if n == 0 {
					first = u
				}
				n++
			}
		}
		if n > 0 {
			out = append(out, "Step "+s.Title()+" is not finished"+where(n, first)+".")
		}
	}
	for _, c := range b.Components {
		var first Unit
		n := 0
		for _, u := range units {
			if b.missing(c, u.ID) > 0 {
				if n == 0 {
					first = u
				}
				n++
			}
		}
		if n > 0 {
			out = append(out, "Component "+c.Part+" is not recorded in full"+where(n, first)+".")
		}
	}
	for _, n := range b.NCs {
		if n.Open() {
			out = append(out, n.Ref()+" has no decision.")
		}
	}
	if b.good() < 1 {
		out = append(out, "No good device is left.")
	}
	return out
}

// worked reports whether a person took part in making or checking the order.
func (b *book) worked(username string) bool {
	return slices.ContainsFunc(b.Entries, func(e Entry) bool { return e.By == username || e.SecondBy == username }) ||
		slices.ContainsFunc(b.Uses, func(u Use) bool { return u.By == username })
}

// sum is the checksum of everything that was reviewed for the release.
func (b *book) sum(files []Attachment) string {
	c := *b
	o := c.Order
	c.Order = Order{Number: o.Number, DeviceID: o.DeviceID, MasterID: o.MasterID, LotCode: o.LotCode, Quantity: o.Quantity, Made: o.Made, Expires: o.Expires, Note: o.Note, Product: o.Product, Maker: o.Maker}
	raw, err := json.Marshal(struct {
		Book  book
		Files []Attachment
	}{c, files})
	if err != nil {
		return ""
	}
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func byPosition(a, b Step) int { return cmp.Compare(a.Position, b.Position) }
