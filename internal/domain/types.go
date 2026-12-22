// Package domain holds the production record of medical devices and the rules
// for steps, components, nonconformances and release.
package domain

import (
	"fmt"
	"strings"
	"time"

	"zenvosoft.com/medical-device-history-record-app/internal/platform/store"
)

const dayLayout = "2006-01-02"

// Day is a calendar day at the site, such as "2026-03-09". Days written like
// this sort correctly.
type Day string

// DayOf returns the local calendar day of t. A zero time gives "".
func DayOf(t time.Time) Day {
	if t.IsZero() {
		return ""
	}
	return Day(t.Local().Format(dayLayout))
}

// Today is the current day at the site.
func Today() Day { return DayOf(time.Now()) }

// ParseDay reads YYYY-MM-DD.
func ParseDay(s string) (Day, bool) {
	t, err := time.ParseInLocation(dayLayout, s, time.Local)
	return DayOf(t), err == nil
}

func (d Day) time() time.Time {
	t, _ := time.ParseInLocation(dayLayout, string(d), time.Local)
	return t
}

// Text is the day for people, or a dash.
func (d Day) Text() string {
	if d == "" {
		return "–"
	}
	return d.time().Format("2 Jan 2006")
}

// Add moves the day by n days.
func (d Day) Add(n int) Day { return DayOf(d.time().AddDate(0, 0, n)) }

// AddMonths moves the day by n months and stays inside the month reached:
// 31 January plus one month is the last day of February.
func (d Day) AddMonths(n int) Day {
	t := d.time()
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, time.Local)
	last := first.AddDate(0, 1, -1).Day()
	return DayOf(first.AddDate(0, 0, min(t.Day(), last)-1))
}

// Settings are the rules of the site.
type Settings struct {
	store.Meta
	Maker        string `json:"maker"` // name and address on labels and records
	Label        string `json:"label"` // text for new devices
	WarnDays     int    `json:"warn_days"`
	Password     bool   `json:"password"`      // for approvals, decisions and release
	PasswordStep bool   `json:"password_step"` // for each step too
}

func defaults() Settings {
	return Settings{
		Label:    "{name}\nREF {ref}\nLOT {lot}\nSN {serial}\nMade {made}\nUse by {expires}\n{maker}\nUDI {udi}",
		WarnDays: 30, Password: true,
	}
}

// Tracking of a device.
const (
	BySerial = "serial" // each device has its own number and record
	ByLot    = "lot"    // the pieces of a lot share one record
)

// Device is a product that is made here.
type Device struct {
	store.Meta
	Ref         string `json:"ref"` // catalogue number
	Name        string `json:"name"`
	DI          string `json:"di"` // GTIN-14, empty if the device has none yet
	Tracking    string `json:"tracking"`
	Prefix      string `json:"prefix"` // of serial numbers
	NextSerial  int    `json:"next_serial"`
	ShelfMonths int    `json:"shelf_months"` // 0 = no expiry
	Label       string `json:"label"`
	Active      bool   `json:"active"`
}

// Title is the catalogue number and name together.
func (d Device) Title() string { return d.Ref + " " + d.Name }

// Serial reports whether every device has its own number.
func (d Device) Serial() bool { return d.Tracking == BySerial }

// Master is one revision of the way a device is built.
type Master struct {
	store.Meta
	DeviceID   int64     `json:"device_id"`
	Revision   int       `json:"revision"`
	Reason     string    `json:"reason"`
	Documents  string    `json:"documents"` // drawings and specifications with their versions
	Editors    []string  `json:"editors"`
	ApprovedBy string    `json:"approved_by"`
	ApprovedAt time.Time `json:"approved_at"`
}

// Approved reports whether the revision can be used and no longer changes.
func (m Master) Approved() bool { return m.ApprovedBy != "" }

// Kinds of step.
const (
	KindWork    = "work"    // done and signed
	KindCheck   = "check"   // passed or failed
	KindMeasure = "measure" // number within limits
	KindLabel   = "label"   // scanned label equals the expected one
)

// Step is one operation or inspection.
type Step struct {
	store.Meta
	MasterID    int64   `json:"master_id"`
	Position    int     `json:"position"`
	Name        string  `json:"name"`
	Instruction string  `json:"instruction"`
	Kind        string  `json:"kind"`
	Unit        string  `json:"unit"`
	HasMin      bool    `json:"has_min"`
	Min         float64 `json:"min"`
	HasMax      bool    `json:"has_max"`
	Max         float64 `json:"max"`
	Once        bool    `json:"once"`      // one time for the whole order
	Equipment   bool    `json:"equipment"` // calibrated equipment must be named
	Second      bool    `json:"second"`    // a second person has to check
}

// Title is the position and name.
func (s Step) Title() string { return fmt.Sprintf("%d. %s", s.Position, s.Name) }

// Limits is the accepted range in words.
func (s Step) Limits() string {
	unit := strings.TrimRight(" "+s.Unit, " ")
	switch {
	case s.Kind != KindMeasure:
		return ""
	case s.HasMin && s.HasMax:
		return fmt.Sprintf("%s to %s%s", Number(s.Min), Number(s.Max), unit)
	case s.HasMin:
		return fmt.Sprintf("at least %s%s", Number(s.Min), unit)
	}
	return fmt.Sprintf("at most %s%s", Number(s.Max), unit)
}

func (s Step) within(v float64) bool { return (!s.HasMin || v >= s.Min) && (!s.HasMax || v <= s.Max) }

// Number writes a number without needless digits.
func Number(v float64) string {
	s := fmt.Sprintf("%.6f", v)
	return strings.TrimRight(strings.TrimRight(s, "0"), ".")
}

// Component is a part that goes into the device.
type Component struct {
	store.Meta
	MasterID int64   `json:"master_id"`
	StepID   int64   `json:"step_id"` // step that cannot be signed without it
	Part     string  `json:"part"`
	Name     string  `json:"name"`
	PerUnit  float64 `json:"per_unit"`
	Unit     string  `json:"unit"`
}

// States of a component lot.
const (
	LotWaiting  = "waiting"
	LotAccepted = "accepted"
	LotRejected = "rejected"
)

// Lot is a delivery of components.
type Lot struct {
	store.Meta
	Part        string  `json:"part"`
	Code        string  `json:"code"`
	Supplier    string  `json:"supplier"`
	Certificate string  `json:"certificate"`
	Quantity    float64 `json:"quantity"`
	Expires     Day     `json:"expires"`
	State       string  `json:"state"`
	DecidedBy   string  `json:"decided_by"`
	Note        string  `json:"note"`
}

// Title is part and lot together.
func (l Lot) Title() string { return l.Part + " lot " + l.Code }

// Expired reports whether the lot can no longer be used on a day. The expiry
// day itself is still good.
func (l Lot) Expired(d Day) bool { return l.Expires != "" && l.Expires < d }

// Equipment is a tool or test device with a calibration date.
type Equipment struct {
	store.Meta
	Code   string `json:"code"`
	Name   string `json:"name"`
	Due    Day    `json:"due"`    // last day of the calibration; empty = needs none
	Report string `json:"report"` // of the last calibration
	Active bool   `json:"active"`
}

// Title is code and name together.
func (e Equipment) Title() string { return e.Code + " " + e.Name }

// Overdue reports whether the calibration has ended before a day.
func (e Equipment) Overdue(d Day) bool { return e.Due != "" && e.Due < d }

// States of an order.
const (
	OrderOpen     = "open"
	OrderReleased = "released"
	OrderRejected = "rejected"
)

// Order is one production run. It is the head of the history record.
type Order struct {
	store.Meta
	Number     string    `json:"number"`
	DeviceID   int64     `json:"device_id"`
	MasterID   int64     `json:"master_id"`
	LotCode    string    `json:"lot_code"`
	Quantity   int       `json:"quantity"`
	Made       Day       `json:"made"`
	Expires    Day       `json:"expires"`
	Note       string    `json:"note"`
	State      string    `json:"state"`
	ClosedBy   string    `json:"closed_by"`
	ClosedAt   time.Time `json:"closed_at"`
	ClosedNote string    `json:"closed_note"`
	Good       int       `json:"good"` // released quantity
	Sum        string    `json:"sum"`  // checksum of the record at release
	// Product and maker as they were when the order started. Later changes of
	// the device do not alter old records.
	Product Device `json:"product"`
	Maker   string `json:"maker"`
}

// Open reports whether work can still be recorded.
func (o Order) Open() bool { return o.State == OrderOpen }

// Unit is one device, or all pieces of a lot when the serial number is empty.
type Unit struct {
	store.Meta
	OrderID  int64  `json:"order_id"`
	Serial   string `json:"serial"`
	Scrapped bool   `json:"scrapped"`
	Lost     int    `json:"lost"` // scrapped pieces of a lot
}

// Label is the serial number, or a word for the lot.
func (u Unit) Label() string {
	if u.Serial == "" {
		return "Whole lot"
	}
	return u.Serial
}

// Entry is a signed step. UnitID is 0 for a step done once for the order.
type Entry struct {
	store.Meta
	OrderID     int64     `json:"order_id"`
	UnitID      int64     `json:"unit_id"`
	StepID      int64     `json:"step_id"`
	Value       float64   `json:"value"`
	Scan        string    `json:"scan"`
	Pass        bool      `json:"pass"`
	EquipmentID int64     `json:"equipment_id"`
	Due         Day       `json:"due"` // calibration date at that moment
	By          string    `json:"by"`
	Note        string    `json:"note"`
	SecondBy    string    `json:"second_by"`
	SecondAt    time.Time `json:"second_at"`
	Concession  int64     `json:"concession"` // nonconformance that accepted it
	VoidBy      string    `json:"void_by"`
	VoidAt      time.Time `json:"void_at"`
	VoidReason  string    `json:"void_reason"`
}

// Use is a component lot built into a device.
type Use struct {
	store.Meta
	OrderID     int64     `json:"order_id"`
	UnitID      int64     `json:"unit_id"`
	ComponentID int64     `json:"component_id"`
	LotID       int64     `json:"lot_id"`
	Quantity    float64   `json:"quantity"`
	PartSerial  string    `json:"part_serial"`
	By          string    `json:"by"`
	OutBy       string    `json:"out_by"` // taken out again
	OutAt       time.Time `json:"out_at"`
	OutReason   string    `json:"out_reason"`
	Back        bool      `json:"back"` // returned to stock
}

// Decisions on a nonconformance.
const (
	DecideRework  = "rework"
	DecideScrap   = "scrap"
	DecideAccept  = "accept"
	DecideMistake = "mistake"
)

// DecisionText is a decision in words.
func DecisionText(d string) string {
	switch d {
	case DecideRework:
		return "Rework"
	case DecideScrap:
		return "Scrap"
	case DecideAccept:
		return "Use as it is"
	case DecideMistake:
		return "Wrong entry, no defect"
	}
	return "Open"
}

// NC is a nonconformance. UnitID is 0 if it concerns the whole order.
type NC struct {
	store.Meta
	OrderID   int64     `json:"order_id"`
	UnitID    int64     `json:"unit_id"`
	EntryID   int64     `json:"entry_id"`
	StepID    int64     `json:"step_id"`
	Text      string    `json:"text"`
	By        string    `json:"by"`
	Decision  string    `json:"decision"`
	FromStep  int64     `json:"from_step"` // rework starts here
	Lost      int       `json:"lost"`
	Reason    string    `json:"reason"`
	DecidedBy string    `json:"decided_by"`
	DecidedAt time.Time `json:"decided_at"`
}

// Ref is the number for people.
func (n NC) Ref() string { return fmt.Sprintf("NC-%05d", n.ID) }

// Open reports whether nobody has decided yet.
func (n NC) Open() bool { return n.Decision == "" }

// DecisionText is the decision in words.
func (n NC) DecisionText() string { return DecisionText(n.Decision) }

// Attachment is a file that belongs to an order.
type Attachment struct {
	store.Meta
	OrderID int64  `json:"order_id"`
	Title   string `json:"title"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Sum     string `json:"sum"` // SHA-256, also the name on disk
	By      string `json:"by"`
}

// Addendum is a remark after release. The released record stays as it is.
type Addendum struct {
	store.Meta
	OrderID int64  `json:"order_id"`
	By      string `json:"by"`
	Text    string `json:"text"`
}

// Shipment sends released devices to a customer.
type Shipment struct {
	store.Meta
	OrderID    int64  `json:"order_id"`
	UnitID     int64  `json:"unit_id"`
	Quantity   int    `json:"quantity"`
	Customer   string `json:"customer"`
	Reference  string `json:"reference"`
	Day        Day    `json:"day"`
	By         string `json:"by"`
	Returned   Day    `json:"returned"`
	ReturnNote string `json:"return_note"`
}

func same(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }
