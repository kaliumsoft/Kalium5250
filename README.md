# Kalium5250

A TN5250 client library in Go (RFC 1205, RFC 4777), for 5250 midrange sessions (AS/400, IBM i).

**Status: early.** Tested against PUB400.COM (IBM i 7.5): sign-on (with and without TLS),
menus, command prompting and WRKACTJOB. 27x132 screens and the 5250 Query reply are
untested on a real host. Enhanced (GUI) 5250, printer sessions, DBCS and file transfer
are not implemented.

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

## Terminal client

```
go run ./cmd/k5250 [-tls] [-model 0|1] [-device NAME] [-debug] host[:port]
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
