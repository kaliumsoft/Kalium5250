# Kalium5250

A TN5250 client library in Go (RFC 1205, RFC 4777), for 5250 midrange sessions (AS/400, IBM i).

**Status: early.** Tested against PUB400.COM (IBM i 7.5): sign-on (with and without TLS),
menus, command prompting and WRKACTJOB. 27x132 screens, the 5250 Query reply, printer
sessions, STARTTLS, the enhanced (GUI) interface and DBCS are untested on a real host.
File transfer is not implemented.

## Library

```go
s, err := kalium5250.Dial(ctx, kalium5250.Config{
	Address:    "host.example.com:23",
	Model:      0, // 0 (24x80, the default) or 1 (also 27x132)
	DeviceName: "MYDEV",
})
if err != nil {
	return err
}
defer s.Close()

for range s.Updates() { // coalesced change notifications
	sc := s.Snapshot()
	if sc.Lock == kalium5250.Unlocked {
		s.Type("userid")
		s.Enter()
		break
	}
	if s.Err() != nil {
		return s.Err()
	}
}
```

`ctx` bounds only `Dial`. `Session` is safe for concurrent use.

## STARTTLS

```go
cfg := kalium5250.Config{Address: "host.example.com:23", StartTLS: true}
```

`StartTLS` upgrades the Telnet connection to TLS before anything else happens; `TLS`,
if set, configures the upgrade. `Dial` fails when the host does not offer STARTTLS or
the upgrade fails. It never falls back to plaintext. Set a deadline on `ctx`: a host
that stays silent is otherwise waited for.

## Enhanced (GUI) interface

```go
cfg := kalium5250.Config{Address: "host.example.com:23", Model: 1, Enhanced: true}
```

`Enhanced` tells the host that windows, selection fields (menu bars, radio buttons,
check boxes, push buttons) and scroll bars may be sent. It is off by default. They are
drawn into `Screen.Cells` as characters, and listed in `Screen.Windows`,
`Screen.Selections` and `Screen.ScrollBars` for a UI that draws its own.

To use a selection field, put the cursor on a choice (arrows, `Tab` or `SetCursor`),
then `Type(" ")` to select or deselect it, `Type` its mnemonic or number, or `Enter` in
an auto-select field. `Delete` deselects. Auto-enter choices send Enter at once. A
window can keep the cursor inside it.

## DBCS

```go
cfg := kalium5250.Config{Address: "host.example.com:23", CCSID: 939}
```

`CCSID` selects a mixed code page: 930/5026, 939/5035 and 1399 (Japanese), 933 and
1364 (Korean), 935 and 1388 (Simplified Chinese), 937 (Traditional Chinese). Leave
`CodePage` unset. The display is a 24x80 IBM-5555-C01.

A double-byte character takes two cells: `Cell.DBCS` is `DBCSLead` on the first, which
holds the rune, and `DBCSTrail` on the second. `Screen.DisplayText` skips the trail
cells. `Type` accepts full-width characters where the field allows them (only, graphic,
either and open fields) and returns `ErrDBCS` elsewhere. With `Printer` set, `CCSID`
selects an IBM-5553-B01 printer and SO/SI data is rendered.

Characters beyond U+FFFF and combining sequences in CCSID 1399 are not mapped. The
tables come from Unicode ICU ([license](docs/UNICODE-LICENSE.txt)).

## Printer sessions

```go
s, err := kalium5250.Dial(ctx, kalium5250.Config{
	Address:    "host.example.com:992",
	TLS:        &tls.Config{},
	DeviceName: "MYPRT",
	Printer: &kalium5250.PrinterConfig{
		Output: file,
		EndJob: func() error { return file.Sync() },
	},
})
var refused *kalium5250.StartupError
if errors.As(err, &refused) {
	log.Fatal(refused.Code) // for example 8902: device not available
}
if err != nil {
	return err
}
<-s.Done() // prints until the host disconnects or s.Close is called
return s.Err()
```

By default host print transform is off and the SCS stream arrives as UTF-8 text, with
`\f` between pages. Fonts and other appearance controls are dropped. With `Transform`
set to a manufacturer type and model (such as `*HPII`), the host converts the data and
`Output` receives it unchanged.

A job is confirmed to the host only after `Output` accepted it. A failed write is
reported to the host and ends the session with `ErrPrinterOutput`. A session that ends
in the middle of a job keeps the partial text, and `Err` matches `io.ErrUnexpectedEOF`.

## Terminal client

```
go run ./cmd/k5250 [-tls] [-model 0|1] [-device NAME] [-ccsid N] [-enhanced] [-debug] host[:port]
```

**Warning:** without `-tls`, everything you type, including your password, is sent
unencrypted. Use `-tls` when the host offers it.

The default port is 23, or 992 with `-tls`. `-debug` logs to stderr, including host
records with screen contents; redirect it to a file.

| Key | Action |
|-----|--------|
| Enter, Tab, Shift+Tab, arrows, Home, Backspace, Del, Ins | as labelled |
| F1-F12, Shift+F1-F12 | F1-F24 (also Esc then `1`..`9` `0` `-` `=` for F1-F12) |
| PgUp, PgDn | roll |
| Esc | Reset (clears a `host error` or other input error) |
| Ctrl+X, Ctrl+K | Field Exit, Field Minus |
| Ctrl+E, Ctrl+N | Erase EOF, New Line |
| Ctrl+L, Ctrl+A, Ctrl+O, Ctrl+U | Clear, Attn, SysReq, Help |
| Ctrl+D | Dup |
| Ctrl+P, Ctrl+T, Ctrl+W | PA1, PA2, PA3 |
| Ctrl+] | quit |

The status line is below the screen. In a window with no spare line (such as 80x24) it is
shown in the window title.

## License

Kalium5250 is dual licensed:

- [AGPL-3.0](LICENSE), free of charge, including for commercial use that
  complies with its terms.
- A [commercial license](COMMERCIAL.md), for use without the AGPL obligations.

Contributions need the [contributor agreement](CLA.md).
