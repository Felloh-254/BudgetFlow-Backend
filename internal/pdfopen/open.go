// Package pdfopen opens (possibly password-protected) PDFs for text
// extraction. The text extractor understands RC4 and AES-128 encryption;
// statements saved with AES-256 (PDF 2.0, e.g. Equity Bank) are first
// decrypted in memory with pdfcpu and then read as a plain PDF.
package pdfopen

import (
	"bytes"
	"errors"

	pdf "github.com/ledongthuc/pdf"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

var (
	// ErrInvalidPassword means the PDF is encrypted and the password is wrong
	// or missing.
	ErrInvalidPassword = errors.New("invalid PDF password")
	// ErrUnreadable means the bytes are not a PDF either library can open.
	ErrUnreadable = errors.New("cannot read this PDF")
)

func init() {
	// Never create or read a pdfcpu config directory on the server.
	api.DisableConfigDir()
}

// Open returns a reader for data, decrypting it with password when needed.
func Open(data []byte, password string) (*pdf.Reader, error) {
	reader, err := openPlain(data, password)
	if err == nil {
		return reader, nil
	}
	wrongPassword := errors.Is(err, pdf.ErrInvalidPassword)

	plain, derr := decrypt(data, password)
	if derr != nil {
		if wrongPassword || errors.Is(derr, pdfcpu.ErrWrongPassword) {
			return nil, ErrInvalidPassword
		}
		return nil, ErrUnreadable
	}
	reader, err = openPlain(plain, "")
	if err != nil {
		return nil, ErrUnreadable
	}
	return reader, nil
}

func openPlain(data []byte, password string) (*pdf.Reader, error) {
	tried := false
	return pdf.NewReaderEncrypted(bytes.NewReader(data), int64(len(data)), func() string {
		if tried {
			return ""
		}
		tried = true
		return password
	})
}

func decrypt(data []byte, password string) (out []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, ErrUnreadable
		}
	}()
	conf := model.NewDefaultConfiguration()
	conf.UserPW = password
	conf.OwnerPW = password
	conf.ValidationMode = model.ValidationRelaxed
	var buf bytes.Buffer
	if err := api.Decrypt(bytes.NewReader(data), &buf, conf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
