package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"zenvosoft.com/medical-device-history-record-app/internal/platform/fault"
	"zenvosoft.com/medical-device-history-record-app/internal/platform/store"
)

// contentType recognises the accepted kinds of file by their content, because
// the name and type sent by a browser prove nothing.
func contentType(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "application/pdf"
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case utf8.Valid(data) && !bytes.ContainsRune(data, 0):
		return "text/plain; charset=utf-8"
	}
	return ""
}

func (s *Service) filePath(sum string) string { return filepath.Join(s.dir, sum) }

// keep writes a file under the name of its checksum. It is on disk before a
// record refers to it.
func (s *Service) keep(data []byte) (sum string, err error) {
	h := sha256.Sum256(data)
	sum = hex.EncodeToString(h[:])
	if old, err := os.ReadFile(s.filePath(sum)); err == nil && bytes.Equal(old, data) {
		return sum, nil
	}
	tmp, err := os.CreateTemp(s.dir, "incoming-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // does nothing after the rename
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), s.filePath(sum))
	}
	return sum, err
}

func (s *Service) readFile(sum string) ([]byte, error) {
	data, err := os.ReadFile(s.filePath(sum))
	if err != nil {
		return nil, fault.Invalid("", "An attached file is missing in the data folder. Restore it from the backup.")
	}
	if h := sha256.Sum256(data); hex.EncodeToString(h[:]) != sum {
		return nil, fault.Invalid("", "An attached file was changed outside this program. Restore it from the backup.")
	}
	return data, nil
}

// Attach adds a file, such as a certificate or a test report, to an order.
func (s *Service) Attach(actor string, order int64, title, name string, data []byte) error {
	if len(data) == 0 {
		return fault.Invalid("", "Choose a file.")
	}
	if contentType(data) == "" {
		return fault.Invalid("", "This kind of file is not accepted. Use PDF, PNG, JPEG or text.")
	}
	sum, err := s.keep(data)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *store.Tx) error {
		if _, err := s.open(tx, order); err != nil {
			return err
		}
		a := Attachment{OrderID: order, Title: title, Name: cleanName(name), Size: int64(len(data)), Sum: sum, By: actor}
		if err := s.attachments.Insert(tx, &a); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "attached", "order", order, title+", "+a.Name)
	})
}

// File returns an attached file after checking that it is unchanged.
func (s *Service) File(id int64) (Attachment, string, []byte, error) {
	var a Attachment
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		a, err = s.attachments.Get(tx, id)
		return err
	})
	if err != nil {
		return a, "", nil, err
	}
	data, err := s.readFile(a.Sum)
	return a, contentType(data), data, err
}

func cleanName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"|?*;`, r) {
			return '_'
		}
		return r
	}, name[strings.LastIndex(name, "/")+1:])
	if r := []rune(name); len(r) > 100 {
		name = string(r[len(r)-100:])
	}
	if strings.Trim(name, ". ") == "" {
		return "file"
	}
	return name
}
