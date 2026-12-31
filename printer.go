// 5250 printer sessions (RFC 4777 sections 8 to 11).

package kalium5250

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/kaliumsoft/Kalium5250/internal/codepage"
	"golang.org/x/text/encoding/charmap"
)

// ErrPrinterOutput distinguishes a failed writer or callback from a host error.
var ErrPrinterOutput = errors.New("kalium5250: printer output failed")

// PrinterConfig configures a printer session.
type PrinterConfig struct {
	// Output receives the print data; the caller owns it. By default the host's
	// SCS stream is rendered as UTF-8 text, with lines ending in "\n" and pages
	// separated by "\f". A Flush method, if present, is called after each job.
	// The last output is written as the session ends: wait for Session.Done
	// before closing the writer.
	Output io.Writer
	// EndJob runs after a complete job has been written and flushed, before the
	// host is told it printed. Writes and EndJob must return promptly.
	EndJob func() error
	// Font is the IBMFONT value, such as "11". Empty leaves it to the host.
	Font string
	// Transform, when set, asks for host print transform for this manufacturer
	// type and model, such as "*HPII". Output then receives the host's printer
	// data unchanged instead of rendered text.
	Transform string
}

// PrinterStatus reports completed jobs and bytes written to Output.
type PrinterStatus struct {
	Jobs  uint64
	Bytes int64
}

// PrinterStatus returns the counters of a printer session.
func (s *Session) PrinterStatus() PrinterStatus {
	if s.printer == nil {
		return PrinterStatus{}
	}
	return PrinterStatus{Jobs: s.printer.jobs.Load(), Bytes: s.printer.bytes.Load()}
}

// StartupError is a host's refusal to start a session or to sign on.
type StartupError struct {
	Code   string // startup response code, such as "8902"
	System string // host system name
	Device string // virtual device name
}

func (e *StartupError) Error() string {
	text := startupCodes[e.Code]
	if text == "" {
		text = "unknown code"
	}
	return fmt.Sprintf("kalium5250: host refused the session: %s (%s)", e.Code, text)
}

// startupCodes are the error codes of RFC 4777 section 10.4.
var startupCodes = map[string]string{
	"2702": "device description not found",
	"2703": "controller description not found",
	"2777": "damaged device description",
	"8901": "device not varied on",
	"8902": "device not available",
	"8903": "device not valid for session",
	"8906": "session initiation failed",
	"8907": "session failure",
	"8910": "controller not valid for session",
	"8916": "no matching device found",
	"8917": "not authorized to object",
	"8918": "job canceled",
	"8920": "object partially damaged",
	"8921": "communications error",
	"8922": "negative response received",
	"8923": "start-up record built incorrectly",
	"8925": "creation of device failed",
	"8928": "change of device failed",
	"8929": "vary on or vary off failed",
	"8930": "message queue does not exist",
	"8934": "start-up for S/36 WSF received",
	"8935": "session rejected",
	"8936": "security failure on session attempt",
	"8937": "automatic sign-on rejected",
	"8940": "automatic configuration failed or not allowed",
	"I904": "source system at incompatible release",
	"I906": "automatic sign-on requested but not allowed",
	// Automatic sign-on.
	"0001": "system error",
	"0002": "user unknown",
	"0003": "user disabled",
	"0004": "invalid password",
	"0005": "password expired",
	"0006": "pre-V2R2 password",
	"0008": "next invalid password will disable the user",
}

// Print record header values (RFC 4777 section 11).
const (
	flowStartup     = 0x80 // first data flow byte
	flowTermination = 0x40
	flowPrinter     = 0x01

	printLastOfChain = 0x08 // first flag byte
	printError       = 0x80

	printData  = 1
	printClear = 2
)

// Negative response diagnostics.
var (
	diagCancel  = []byte{0x08, 0x11, 0x02, 0x00}
	diagInvalid = []byte{0x08, 0x11, 0x02, 0x28}
)

// printerState is owned by the reader goroutine, except for the counters.
type printerState struct {
	cfg   PrinterConfig
	cp    codepage.Page
	jobs  atomic.Uint64
	bytes atomic.Int64

	started bool  // the startup response reported success
	active  bool  // a job has data and has not ended
	failure error // the job failed; its partial output is not flushed

	page *codepage.MixedPage // nil for a single-byte printer
	igc  byte                // IBMIGCFEAT language

	scsState
}

func newPrinter(cfg PrinterConfig, cp codepage.Page) *printerState {
	p := &printerState{cfg: cfg, cp: cp}
	p.scsReset()
	return p
}

// validValue limits a USERVAR value to what RFC 4777 allows.
func validValue(v string) bool {
	return len(v) <= 10 && strings.IndexFunc(v, func(r rune) bool { return r <= ' ' || r > '~' }) < 0
}

func (p *printerState) environment(out []byte) []byte {
	if p.igc != 0 {
		out = appendUserVar(out, "IBMIGCFEAT", "2424"+string(rune(p.igc))+"0")
	}
	if p.cfg.Font != "" {
		out = appendUserVar(out, "IBMFONT", p.cfg.Font)
	}
	if p.cfg.Transform == "" {
		return appendUserVar(out, "IBMTRANSFORM", "0")
	}
	out = appendUserVar(out, "IBMTRANSFORM", "1")
	return appendUserVar(out, "IBMMFRTYPMDL", p.cfg.Transform)
}

// printRecord handles one record of a printer session.
func (s *Session) printRecord(rec []byte) error {
	p := s.printer
	if len(rec) < 10 || binary.BigEndian.Uint16(rec[2:]) != 0x12a0 || rec[6] < 4 || 6+int(rec[6]) > len(rec) {
		return fmt.Errorf("%w: bad record header", errData)
	}
	data := rec[6+int(rec[6]):]
	switch {
	case rec[4]&flowStartup != 0:
		if err := p.startup(data); err != nil {
			return err
		}
		s.readyOnce.Do(func() { close(s.ready) })
		s.changed()
		return nil
	case !p.started:
		return fmt.Errorf("%w: no startup response", errData)
	case rec[4]&flowTermination != 0:
		return nil
	case rec[4]&flowPrinter == 0:
		return fmt.Errorf("%w: unexpected record", errData)
	}

	flags, op := rec[7], rec[9]
	var err error
	switch op {
	case printData:
		if flags&printLastOfChain != 0 && (len(data) == 0 || len(data) == 1 && data[0] == 0) {
			err = p.endJob() // The null print record ends a job.
		} else {
			err = p.print(data)
		}
	case printClear:
		p.discard()
	default:
		err = fmt.Errorf("%w: printer operation %#02x", errData, op)
	}
	if err != nil {
		p.failure = err
		diag := diagInvalid
		if errors.Is(err, ErrPrinterOutput) {
			diag = diagCancel
		}
		// The host learns that the data was not printed before we hang up.
		return errors.Join(err, s.printReply(printError, op, diag))
	}
	if err := s.printReply(0, op, nil); err != nil {
		return err
	}
	s.changed()
	return nil
}

// startup handles the printer's startup response.
func (p *printerState) startup(data []byte) error {
	err := startupResponse(data, "I901", "I902", "I906")
	p.started = err == nil
	return err
}

// startupResponse reads the response code, system name and device name, which
// follow five fixed bytes (RFC 4777 section 10). A code not in ok is returned
// as a *StartupError.
func startupResponse(data []byte, ok ...string) error {
	if len(data) < 9 {
		return fmt.Errorf("%w: short startup response", errData)
	}
	text := func(from, to int) string {
		var b []rune
		for _, c := range data[min(from, len(data)):min(to, len(data))] {
			if r := charmap.CodePage037.DecodeByte(c); r > ' ' && r <= '~' {
				b = append(b, r)
			}
		}
		return string(b)
	}
	code := text(5, 9)
	if slices.Contains(ok, code) {
		return nil
	}
	return &StartupError{Code: code, System: text(9, 17), Device: text(17, 27)}
}

func (p *printerState) print(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	p.active = true
	if p.cfg.Transform != "" {
		return p.write(data)
	}
	return p.scs(data)
}

func (p *printerState) write(b []byte) error {
	n, err := p.cfg.Output.Write(b)
	p.bytes.Add(int64(n))
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPrinterOutput, err)
	}
	return nil
}

func (p *printerState) flush() error {
	if f, ok := p.cfg.Output.(interface{ Flush() error }); ok {
		if err := f.Flush(); err != nil {
			return fmt.Errorf("%w: %w", ErrPrinterOutput, err)
		}
	}
	return nil
}

// discard drops the buffered part of the current job.
func (p *printerState) discard() {
	p.scsReset()
	p.active = false
}

func (p *printerState) endJob() error {
	if len(p.pending) != 0 {
		return fmt.Errorf("%w: truncated SCS control", errData)
	}
	if !p.active {
		return nil
	}
	if !p.blank() {
		if err := p.flushLine(true); err != nil {
			return err
		}
	}
	if err := p.flush(); err != nil {
		return err
	}
	if p.cfg.EndJob != nil {
		if err := p.cfg.EndJob(); err != nil {
			return fmt.Errorf("%w: %w", ErrPrinterOutput, err)
		}
	}
	p.jobs.Add(1)
	p.discard()
	return nil
}

// closePartial keeps the received text of a job that the session end cut off,
// and reports it as incomplete.
func (p *printerState) closePartial() error {
	if p.failure != nil || !p.active {
		return nil
	}
	var err error
	if !p.blank() {
		err = p.flushLine(false)
	}
	return errors.Join(err, p.flush(), io.ErrUnexpectedEOF)
}

// printReply answers a print record: print complete, or with flags a negative
// response carrying a diagnostic.
func (s *Session) printReply(flags, op byte, diag []byte) error {
	rec := []byte{0, byte(10 + len(diag)), 0x12, 0xa0, 0x01, 0x02, byte(4 + len(diag)), flags, 0, op}
	return s.frame(append(rec, diag...))
}
