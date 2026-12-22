package domain

import (
	"math"
	"strings"
	"testing"

	"zenvosoft.com/medical-device-history-record-app/internal/platform/store"
)

func id(n int64) store.Meta { return store.Meta{ID: n} }

func sample() *book {
	return &book{
		Order: Order{Meta: id(1), State: OrderOpen, Quantity: 2}, Device: Device{Tracking: BySerial},
		Steps: []Step{
			{Meta: id(1), Position: 10, Name: "Clear", Once: true, Kind: KindWork},
			{Meta: id(2), Position: 20, Name: "Join", Kind: KindWork},
			{Meta: id(3), Position: 30, Name: "Leak", Kind: KindMeasure, HasMax: true, Max: 5, Second: true},
			{Meta: id(4), Position: 40, Name: "Sterilise", Once: true, Kind: KindCheck},
		},
		Components: []Component{{Meta: id(1), StepID: 2, Part: "V-1", PerUnit: 0.3}},
		Units:      []Unit{{Meta: id(1), Serial: "A1"}, {Meta: id(2), Serial: "A2"}},
	}
}

func TestStepsComeInOrder(t *testing.T) {
	b := sample()
	refused := func(step int, unit int64, part string) {
		t.Helper()
		if err := b.ready(b.Steps[step], unit); err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("step %d of unit %d: %v, want %q", step, unit, err, part)
		}
	}
	allowed := func(step int, unit int64) {
		t.Helper()
		if err := b.ready(b.Steps[step], unit); err != nil {
			t.Errorf("step %d of unit %d: %v", step, unit, err)
		}
	}
	sign := func(step, unit int64, pass bool) *Entry {
		b.Entries = append(b.Entries, Entry{Meta: id(int64(len(b.Entries) + 1)), StepID: step, UnitID: unit, Pass: pass})
		return &b.Entries[len(b.Entries)-1]
	}
	allowed(0, 0)
	refused(1, 1, "Clear is not finished")
	sign(1, 0, true)
	refused(0, 0, "already recorded")
	refused(1, 1, "component V-1")
	for range 3 { // three times 0.1 must be enough for 0.3
		b.Uses = append(b.Uses, Use{ComponentID: 1, UnitID: 1, Quantity: 0.1})
	}
	allowed(1, 1)
	refused(1, 2, "component V-1")
	sign(2, 1, true)
	allowed(2, 1)
	sign(3, 1, true)
	if b.done(b.Steps[2], 1) {
		t.Error("the second person is missing")
	}
	b.Entries[2].SecondBy = "eve"
	refused(3, 0, "Join is not finished")
	b.Units[1].Scrapped = true
	allowed(3, 0)
	if done, all := b.progress(); done != 3 || all != 4 || b.good() != 1 {
		t.Errorf("progress %d of %d, good %d", done, all, b.good())
	}
	b.NCs = []NC{{Meta: id(7), UnitID: 1}}
	refused(3, 0, "NC-00007")
	b.NCs[0].Decision = DecideAccept
	sign(4, 0, false)
	if g := b.gaps(); len(g) != 1 || !strings.Contains(g[0], "Sterilise") {
		t.Errorf("gaps %v", g)
	}
	b.Entries[3].Concession = 7
	if g := b.gaps(); len(g) != 0 {
		t.Errorf("gaps %v", g)
	}
	if !b.worked("eve") || b.worked("quinn") {
		t.Error("who worked on the order")
	}
}

func TestChecksumFindsChanges(t *testing.T) {
	b := sample()
	base := b.sum(nil)
	b.Order.State, b.Order.ClosedBy = OrderReleased, "quinn"
	if b.sum(nil) != base {
		t.Error("the release itself must not change the checksum")
	}
	if b.sum([]Attachment{{Sum: "x"}}) == base {
		t.Error("an added file is not noticed")
	}
	b.Steps[2].Max = 6
	if b.sum(nil) == base {
		t.Error("a changed limit is not noticed")
	}
}

func TestUDI(t *testing.T) {
	for s, want := range map[string]bool{"00614141999996": true, "00614141999997": false, "614141999996": false, "0061414199999A": false, "": false} {
		if CheckDI(s) != want {
			t.Errorf("%q", s)
		}
	}
	d := Device{DI: "00614141999996", Name: "Pump", Ref: "P-1", Label: "{name} {ref}\nSN {serial}\nEXP {expires}\n{udi}"}
	o := Order{LotCode: "L7", Made: "2026-01-31", Expires: Day("2026-01-31").AddMonths(1)}
	u := Unit{Serial: "A1"}
	want := "(01)00614141999996(11)260131(17)260228(10)L7(21)A1"
	if got := UDI(d, o, u); got != want {
		t.Errorf("%s", got)
	}
	for _, scan := range []string{want, "]d201006141419999961126013117260228" + "10L7\x1d21A1", " 0100614141999996112601311726022810L721A1\r\n"} {
		if scanned(scan) != scanned(want) {
			t.Errorf("%q becomes %q", scan, scanned(scan))
		}
	}
	o.Expires = ""
	if got := LabelText(d, o, Unit{}, ""); got != "Pump P-1\n(01)00614141999996(11)260131(10)L7" {
		t.Errorf("label %q", got)
	}
	if CleanCode("a1") || CleanCode("") || CleanCode("A(1") || !CleanCode("LOT-7/2.B") || CleanCode(strings.Repeat("A", 21)) {
		t.Error("codes")
	}
}

func TestStatistics(t *testing.T) {
	x := StepStat{Step: Step{HasMin: true, Min: 0, HasMax: true, Max: 10}}
	x.statistics([]float64{4, 6, 5, 5})
	// Mean 5, squares 1+1+0+0 = 2, 2/3 under the root, 5 / (3 × 0.8165) = 2.04.
	if x.Mean != 5 || math.Abs(x.Spread-0.81650) > 1e-4 || math.Abs(x.Cpk-2.04124) > 1e-4 || !x.HasCpk {
		t.Errorf("%+v", x)
	}
	y := StepStat{Step: x.Step}
	y.statistics([]float64{5, 5, 5})
	z := StepStat{Step: x.Step}
	z.statistics(nil)
	if y.HasCpk || z.HasCpk || z.Mean != 0 {
		t.Error("no Cpk without spread")
	}
}

func TestLimits(t *testing.T) {
	s := Step{Kind: KindMeasure, Unit: "bar", HasMin: true, Min: 1.5, HasMax: true, Max: 2}
	if s.Limits() != "1.5 to 2 bar" || !s.within(1.5) || !s.within(2) || s.within(2.0001) {
		t.Error(s.Limits())
	}
	if Number(100) != "100" || Number(0) != "0" || Number(-0.25) != "-0.25" {
		t.Error("numbers")
	}
}
