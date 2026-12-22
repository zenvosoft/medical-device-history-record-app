package domain

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"zenvosoft.com/medical-device-history-record-app/internal/platform/audit"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/fault"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/store"
)

// Service is the entry point to all operations.
type Service struct {
	db          *store.DB
	log         *audit.Log
	dir         string // attached files
	settings    *store.Table[Settings, *Settings]
	devices     *store.Table[Device, *Device]
	masters     *store.Table[Master, *Master]
	steps       *store.Table[Step, *Step]
	components  *store.Table[Component, *Component]
	lots        *store.Table[Lot, *Lot]
	equipment   *store.Table[Equipment, *Equipment]
	orders      *store.Table[Order, *Order]
	units       *store.Table[Unit, *Unit]
	entries     *store.Table[Entry, *Entry]
	uses        *store.Table[Use, *Use]
	ncs         *store.Table[NC, *NC]
	attachments *store.Table[Attachment, *Attachment]
	addenda     *store.Table[Addendum, *Addendum]
	shipments   *store.Table[Shipment, *Shipment]
}

// New registers the tables and creates the folder for attached files.
func New(db *store.DB, log *audit.Log, dataDir string) (*Service, error) {
	dir := filepath.Join(dataDir, "files")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create folder for files: %w", err)
	}
	return &Service{
		db: db, log: log, dir: dir,
		settings:    store.NewTable[Settings](db, "settings"),
		devices:     store.NewTable[Device](db, "devices"),
		masters:     store.NewTable[Master](db, "masters"),
		steps:       store.NewTable[Step](db, "steps"),
		components:  store.NewTable[Component](db, "components"),
		lots:        store.NewTable[Lot](db, "component_lots"),
		equipment:   store.NewTable[Equipment](db, "equipment"),
		orders:      store.NewTable[Order](db, "orders"),
		units:       store.NewTable[Unit](db, "units"),
		entries:     store.NewTable[Entry](db, "entries"),
		uses:        store.NewTable[Use](db, "component_uses"),
		ncs:         store.NewTable[NC](db, "nonconformances"),
		attachments: store.NewTable[Attachment](db, "attachments"),
		addenda:     store.NewTable[Addendum](db, "addenda"),
		shipments:   store.NewTable[Shipment](db, "shipments"),
	}, nil
}

func now() time.Time { return time.Now().UTC() }

func (s *Service) rules(tx *store.Tx) Settings {
	if v, ok := s.settings.First(tx, nil); ok {
		return v
	}
	return defaults()
}

// Settings returns the rules of the site.
func (s *Service) Settings() (Settings, error) {
	var v Settings
	err := s.db.View(func(tx *store.Tx) error {
		v = s.rules(tx)
		return nil
	})
	return v, err
}

// SaveSettings replaces the rules of the site.
func (s *Service) SaveSettings(actor string, v Settings) error {
	return s.db.Update(func(tx *store.Tx) error {
		old, exists := s.settings.First(tx, nil)
		var err error
		if exists {
			v.Meta = old.Meta
			err = s.settings.Update(tx, &v)
		} else {
			err = s.settings.Insert(tx, &v)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "settings", v.ID, fmt.Sprintf("Maker: %s. Password for decisions: %t, for steps: %t", v.Maker, v.Password, v.PasswordStep))
	})
}

// SaveDevice adds a device when d.ID is zero and changes it otherwise.
func (s *Service) SaveDevice(actor string, d Device) (int64, error) {
	if d.DI != "" && !CheckDI(d.DI) {
		return 0, fault.Invalid("di", "This is not a GTIN with 14 digits and a correct check digit. Fill shorter ones with zeros in front.")
	}
	if d.Serial() && !CleanCode(d.Prefix+"00001") {
		return 0, fault.Invalid("prefix", "Use capital letters, digits, hyphens, dots or slashes, at most 15.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.devices.First(tx, func(x Device) bool { return x.ID != d.ID && same(x.Ref, d.Ref) }); dup {
			return fault.Invalid("ref", "%s already exists.", d.Ref)
		}
		if _, dup := s.devices.First(tx, func(x Device) bool { return d.DI != "" && x.ID != d.ID && x.DI == d.DI }); dup {
			return fault.Invalid("di", "Another device has this identifier.")
		}
		action := "changed"
		var err error
		if d.ID == 0 {
			action, d.Active = "created", true
			err = s.devices.Insert(tx, &d)
		} else {
			old, gerr := s.devices.Get(tx, d.ID)
			if gerr != nil {
				return gerr
			}
			used := s.orders.Count(tx, func(o Order) bool { return o.DeviceID == d.ID }) > 0
			if used && d.Tracking != old.Tracking {
				return fault.Invalid("tracking", "Records exist, so this cannot change.")
			}
			if d.Prefix == old.Prefix && d.NextSerial < old.NextSerial {
				return fault.Invalid("next_serial", "Serial numbers up to %d are given.", old.NextSerial-1)
			}
			d.Meta = old.Meta
			err = s.devices.Update(tx, &d)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, action, "device", d.ID, fmt.Sprintf("%s, identifier %s, by %s, %d months", d.Title(), cmp.Or(d.DI, "none"), d.Tracking, d.ShelfMonths))
	})
	return d.ID, err
}

// DeviceRow is a device in a list.
type DeviceRow struct {
	Device  Device
	Current Master
	Orders  int
	Open    int
}

func (s *Service) current(tx *store.Tx, device int64) Master {
	var out Master
	for _, m := range s.masters.List(tx, func(m Master) bool { return m.DeviceID == device && m.Approved() }) {
		if m.Revision > out.Revision {
			out = m
		}
	}
	return out
}

// Devices lists devices by catalogue number.
func (s *Service) Devices(search string) ([]DeviceRow, error) {
	var out []DeviceRow
	search = strings.ToLower(search)
	err := s.db.View(func(tx *store.Tx) error {
		for _, d := range s.devices.List(tx, func(d Device) bool { return strings.Contains(strings.ToLower(d.Title()+" "+d.DI), search) }) {
			out = append(out, DeviceRow{d, s.current(tx, d.ID), s.orders.Count(tx, func(o Order) bool { return o.DeviceID == d.ID }),
				s.orders.Count(tx, func(o Order) bool { return o.DeviceID == d.ID && o.Open() })})
		}
		return nil
	})
	slices.SortFunc(out, func(a, b DeviceRow) int { return strings.Compare(a.Device.Ref, b.Device.Ref) })
	return out, err
}

// DeviceView is the page of a device.
type DeviceView struct {
	Device  Device
	Masters []Master // newest first
	Current Master
	Orders  []OrderRow
	History []audit.Entry
}

// Device loads the page of a device.
func (s *Service) Device(id int64) (DeviceView, error) {
	var v DeviceView
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		if v.Device, err = s.devices.Get(tx, id); err != nil {
			return err
		}
		v.Masters = s.masters.List(tx, func(m Master) bool { return m.DeviceID == id })
		slices.SortFunc(v.Masters, func(a, b Master) int { return cmp.Compare(b.Revision, a.Revision) })
		v.Current = s.current(tx, id)
		for _, o := range s.orders.List(tx, func(o Order) bool { return o.DeviceID == id }) {
			b, err := s.book(tx, o.ID)
			if err != nil {
				return err
			}
			v.Orders = append(v.Orders, b.row())
		}
		slices.Reverse(v.Orders)
		v.History = s.log.For(tx, "device", id)
		return nil
	})
	return v, err
}

// NewMaster starts a revision with the steps and components of the last one.
func (s *Service) NewMaster(actor string, device int64, reason, documents string) (int64, error) {
	var m Master
	err := s.db.Update(func(tx *store.Tx) error {
		d, err := s.devices.Get(tx, device)
		if err != nil {
			return err
		}
		var last Master
		for _, x := range s.masters.List(tx, func(x Master) bool { return x.DeviceID == device }) {
			if !x.Approved() {
				return fault.Invalid("", "Revision %d is still a draft.", x.Revision)
			}
			if x.Revision > last.Revision {
				last = x
			}
		}
		m = Master{DeviceID: device, Revision: last.Revision + 1, Reason: reason, Documents: documents, Editors: []string{actor}}
		if err := s.masters.Insert(tx, &m); err != nil {
			return err
		}
		ids := map[int64]int64{}
		for _, x := range s.steps.List(tx, func(x Step) bool { return x.MasterID == last.ID }) {
			old := x.ID
			x.Meta, x.MasterID = store.Meta{}, m.ID
			if err := s.steps.Insert(tx, &x); err != nil {
				return err
			}
			ids[old] = x.ID
		}
		for _, x := range s.components.List(tx, func(x Component) bool { return x.MasterID == last.ID }) {
			x.Meta, x.MasterID, x.StepID = store.Meta{}, m.ID, ids[x.StepID]
			if err := s.components.Insert(tx, &x); err != nil {
				return err
			}
		}
		return s.log.Add(tx, actor, "started", "master", m.ID, fmt.Sprintf("%s revision %d: %s", d.Title(), m.Revision, reason))
	})
	return m.ID, err
}

// draft loads a revision that can still be changed and notes who changes it.
func (s *Service) draft(tx *store.Tx, actor string, id int64) (Master, error) {
	m, err := s.masters.Get(tx, id)
	if err != nil {
		return m, err
	}
	if m.Approved() {
		return m, fault.Invalid("", "Revision %d is approved and no longer changes. Start a new revision.", m.Revision)
	}
	if !slices.Contains(m.Editors, actor) {
		m.Editors = append(slices.Clone(m.Editors), actor)
		err = s.masters.Update(tx, &m)
	}
	return m, err
}

// SaveMaster changes reason and documents of a draft.
func (s *Service) SaveMaster(actor string, id int64, reason, documents string) error {
	return s.db.Update(func(tx *store.Tx) error {
		m, err := s.draft(tx, actor, id)
		if err != nil {
			return err
		}
		m.Reason, m.Documents = reason, documents
		if err := s.masters.Update(tx, &m); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "master", id, reason+". "+documents)
	})
}

// SaveStep adds or changes a step of a draft.
func (s *Service) SaveStep(actor string, x Step) error {
	if x.Kind == KindMeasure {
		if !x.HasMin && !x.HasMax {
			return fault.Invalid("min", "Give at least one limit.")
		}
		if x.HasMin && x.HasMax && x.Min > x.Max {
			return fault.Invalid("max", "The upper limit is below the lower one.")
		}
	} else {
		x.Unit, x.HasMin, x.HasMax, x.Min, x.Max = "", false, false, 0, 0
	}
	return s.db.Update(func(tx *store.Tx) error {
		m, err := s.draft(tx, actor, x.MasterID)
		if err != nil {
			return err
		}
		d, err := s.devices.Get(tx, m.DeviceID)
		if err != nil {
			return err
		}
		if !d.Serial() {
			x.Once = false // a lot has one record anyway
		}
		if x.Once && x.Kind == KindLabel {
			return fault.Invalid("once", "The label of each device has to be checked.")
		}
		if _, dup := s.steps.First(tx, func(y Step) bool { return y.MasterID == x.MasterID && y.ID != x.ID && y.Position == x.Position }); dup {
			return fault.Invalid("position", "Step %d already exists.", x.Position)
		}
		action := "changed step"
		if x.ID == 0 {
			action = "added step"
			err = s.steps.Insert(tx, &x)
		} else {
			old, gerr := s.steps.Get(tx, x.ID)
			if gerr != nil {
				return gerr
			}
			if old.MasterID != x.MasterID {
				return store.ErrNotFound
			}
			x.Meta = old.Meta
			err = s.steps.Update(tx, &x)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, action, "master", x.MasterID, strings.TrimSpace(x.Title()+" "+x.Limits()))
	})
}

// DeleteStep removes a step from a draft.
func (s *Service) DeleteStep(actor string, id int64) (int64, error) {
	var master int64
	err := s.db.Update(func(tx *store.Tx) error {
		x, err := s.steps.Get(tx, id)
		if err != nil {
			return err
		}
		master = x.MasterID
		if _, err := s.draft(tx, actor, master); err != nil {
			return err
		}
		if c, ok := s.components.First(tx, func(c Component) bool { return c.StepID == id }); ok {
			return fault.Invalid("", "The component %s belongs to this step. Move it first.", c.Part)
		}
		if err := s.steps.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "removed step", "master", master, x.Title())
	})
	return master, err
}

// SaveComponent adds or changes a component of a draft.
func (s *Service) SaveComponent(actor string, x Component) error {
	return s.db.Update(func(tx *store.Tx) error {
		if _, err := s.draft(tx, actor, x.MasterID); err != nil {
			return err
		}
		if st, err := s.steps.Get(tx, x.StepID); err != nil || st.MasterID != x.MasterID {
			return fault.Invalid("step_id", "Choose a step of this revision.")
		}
		if _, dup := s.components.First(tx, func(y Component) bool { return y.MasterID == x.MasterID && y.ID != x.ID && same(y.Part, x.Part) }); dup {
			return fault.Invalid("part", "%s is already in the list.", x.Part)
		}
		var err error
		if x.ID == 0 {
			err = s.components.Insert(tx, &x)
		} else {
			old, gerr := s.components.Get(tx, x.ID)
			if gerr != nil {
				return gerr
			}
			if old.MasterID != x.MasterID {
				return store.ErrNotFound
			}
			x.Meta = old.Meta
			err = s.components.Update(tx, &x)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, "saved component", "master", x.MasterID, fmt.Sprintf("%s %s, %s %s per device", x.Part, x.Name, Number(x.PerUnit), x.Unit))
	})
}

// DeleteComponent removes a component from a draft.
func (s *Service) DeleteComponent(actor string, id int64) (int64, error) {
	var master int64
	err := s.db.Update(func(tx *store.Tx) error {
		x, err := s.components.Get(tx, id)
		if err != nil {
			return err
		}
		master = x.MasterID
		if _, err := s.draft(tx, actor, master); err != nil {
			return err
		}
		if err := s.components.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "removed component", "master", master, x.Part)
	})
	return master, err
}

// Approve makes a revision the one for new orders.
func (s *Service) Approve(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		m, err := s.masters.Get(tx, id)
		if err != nil {
			return err
		}
		if m.Approved() {
			return fault.Invalid("", "Revision %d is approved already.", m.Revision)
		}
		if slices.Contains(m.Editors, actor) {
			return fault.Invalid("", "You worked on this revision. Another person has to approve it.")
		}
		steps := s.steps.List(tx, func(x Step) bool { return x.MasterID == id })
		if len(steps) == 0 {
			return fault.Invalid("", "Add at least one step.")
		}
		if !slices.ContainsFunc(steps, func(x Step) bool { return x.Kind == KindLabel }) {
			return fault.Invalid("", "Add a step that checks the label. The record has to show the label and identification of the device.")
		}
		m.ApprovedBy, m.ApprovedAt = actor, now()
		if err := s.masters.Update(tx, &m); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "approved", "master", id, fmt.Sprintf("Revision %d", m.Revision))
	})
}

// MasterView is the page of a revision.
type MasterView struct {
	Device     Device
	Master     Master
	Current    bool
	Steps      []Step
	Components []ComponentRow
	History    []audit.Entry
}

// ComponentRow is a component with its step.
type ComponentRow struct {
	Component Component
	Step      Step
}

// Master loads the page of a revision.
func (s *Service) Master(id int64) (MasterView, error) {
	var v MasterView
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		if v.Master, err = s.masters.Get(tx, id); err != nil {
			return err
		}
		if v.Device, err = s.devices.Get(tx, v.Master.DeviceID); err != nil {
			return err
		}
		v.Current = s.current(tx, v.Device.ID).ID == id
		v.Steps = s.steps.List(tx, func(x Step) bool { return x.MasterID == id })
		slices.SortFunc(v.Steps, byPosition)
		for _, c := range s.components.List(tx, func(c Component) bool { return c.MasterID == id }) {
			st, _ := (&book{Steps: v.Steps}).step(c.StepID)
			v.Components = append(v.Components, ComponentRow{c, st})
		}
		slices.SortFunc(v.Components, func(a, b ComponentRow) int {
			return cmp.Or(cmp.Compare(a.Step.Position, b.Step.Position), strings.Compare(a.Component.Part, b.Component.Part))
		})
		v.History = s.log.For(tx, "master", id)
		return nil
	})
	return v, err
}

// Step returns one step.
func (s *Service) Step(id int64) (Step, error) {
	var x Step
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		x, err = s.steps.Get(tx, id)
		return err
	})
	return x, err
}

// Component returns one component.
func (s *Service) Component(id int64) (Component, error) {
	var x Component
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		x, err = s.components.Get(tx, id)
		return err
	})
	return x, err
}
