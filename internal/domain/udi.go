package domain

import "strings"

// CheckDI reports whether s is a GTIN-14 with a correct check digit. From the
// right, digits count 1 and 3 in turn; the sum is a multiple of 10.
func CheckDI(s string) bool {
	if len(s) != 14 {
		return false
	}
	sum := 0
	for i := range len(s) {
		n := int(s[i] - '0')
		if n < 0 || n > 9 {
			return false
		}
		if i%2 == 0 {
			n *= 3
		}
		sum += n
	}
	return sum%10 == 0
}

// CleanCode reports whether a lot or serial number fits on a label: 1 to 20
// capital letters, digits, hyphens, dots or slashes.
func CleanCode(s string) bool {
	if s == "" || len(s) > 20 {
		return false
	}
	return strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-./") == "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-./", r)
	})
}

func short(d Day) string { return strings.ReplaceAll(string(d), "-", "")[2:] }

// UDI is the readable GS1 text of a device: (01) device identifier, (11) day
// of production, (17) expiry, (10) lot and (21) serial number. It is empty as
// long as the device has no identifier.
func UDI(d Device, o Order, u Unit) string {
	if d.DI == "" {
		return ""
	}
	s := "(01)" + d.DI + "(11)" + short(o.Made)
	if o.Expires != "" {
		s += "(17)" + short(o.Expires)
	}
	s += "(10)" + o.LotCode
	if u.Serial != "" {
		s += "(21)" + u.Serial
	}
	return s
}

// scanned brings a scan and the readable text to the same form. Scanners send
// the text without brackets, some with a prefix like "]d2", and a control
// character after fields of varying length.
func scanned(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 3 && s[0] == ']' {
		s = s[3:]
	}
	return strings.Map(func(r rune) rune {
		if r <= ' ' || r == '(' || r == ')' {
			return -1
		}
		return r
	}, s)
}

// expectedScan is what the label step compares with: the UDI, or lot and
// serial number for a device without identifier.
func expectedScan(d Device, o Order, u Unit) string {
	if s := UDI(d, o, u); s != "" {
		return s
	}
	if u.Serial != "" {
		return u.Serial
	}
	return o.LotCode
}

// LabelText fills the label of a device. Lines whose only content would be
// an empty field are left out.
func LabelText(d Device, o Order, u Unit, maker string) string {
	date := func(x Day) string {
		if x == "" {
			return ""
		}
		return string(x)
	}
	fields := map[string]string{"{name}": d.Name, "{ref}": d.Ref, "{lot}": o.LotCode, "{serial}": u.Serial, "{made}": date(o.Made),
		"{expires}": date(o.Expires), "{maker}": maker, "{udi}": UDI(d, o, u)}
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(d.Label, "\r", ""), "\n") {
		empty := false
		for k, v := range fields {
			if strings.Contains(line, k) {
				empty = empty || v == ""
				line = strings.ReplaceAll(line, k, v)
			}
		}
		if !empty {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}
