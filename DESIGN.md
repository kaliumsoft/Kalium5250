# Kalium5250 design (option C: core library + example client)

## Intent
A TN5250 / TN5250E client library in Go for 5250 midrange sessions (AS/400, iSeries),
modeled on Kalium3270. Start small: a working core that connects, renders 5250 screens,
and accepts keyboard input. Partitions, IND$FILE transfers, printer sessions and NVT
are deliberately out of scope for now and can be added later the way Kalium3270 grew them.

## Why
User asked to build a TN5250 library for Go "as we build the ../Kalium3270 one" —
same dual-licensed, same structure, same coding standards, starting small.

## Goals / non-goals
- Goals: Dial+negotiate TN5250E over Telnet (TERMINAL-TYPE, BINARY, EOR, NEW-ENVIRON),
  parse 5250 data stream (WTD/RIF/Clear), EBCDIC<->Unicode via code page 037,
  screen snapshot + field-aware keyboard input (Type, Enter, PF, PA, Clear, Tab,
  BackTab, Home, arrows, Backspace, Delete, EraseEOF, EraseInput, Reset, Insert,
  Dup, FieldMark, CursorSelect, Attn), concurrent-safe Session, Updates channel.
- Non-goals (v1): partitions, IND$FILE transfer, printer sessions, NVT text mode,
  TN3270E compatibility, CCSID/mixed EBCDIC, TLS (plain TCP only; TLS config can be
  wrapped by the caller).

## Approach
Single implementation modeled file-for-file on Kalium3270:
- config.go: Config, Dial (mirrors session.go Dial subset)
- telnet.go: Telnet option negotiation (optTN5250E=42, optNewEnviron=39), device type "IBM-5251-11"
- datastream.go: 5250 commands WTD=0xF1, RIF=0xF4, Clear=0xF6, Restore=0xF3,
  field attribute byte, orders SF/SBA/IC/EUA/RA/PT. Scans for command bytes
  within records since some servers concatenate multiple commands.
- screen.go: Cell, Screen, screen, snapshot, EBCDIC decode via code page
- keyboard.go: editable, typeText, enterText, attention, field navigation
- charset.go: encode/decode via charmap.CodePage037
- fields.go: field validation bits (Trigger, MandatoryEntry, MandatoryFill)
- session.go: Session type, Updates/Done/Err/Close/Snapshot/MaxSize/Model/LUName/TN5250E
- errors.go: ErrLocked, ErrProtected, ErrNumeric, ErrOverflow, ErrUnmappable, ErrNotSupported, ErrRange, ErrClosed
- cmd/k5250/main.go: example client (connect, print screens, read keys from stdin)

## Constraints
- Follow Kalium3270 conventions: immutable snapshot copies, mutex-guarded session
  state, write mutex serializing host writes, coalesced Updates channel, ErrRange for
  out-of-range, printable() for host-supplied names, maxRecord/maxSub limits.
- Dual licensed AGPL-3.0 + commercial (copy LICENSE/COMMERCIAL/CLA from Kalium3270).
- Module: github.com/kaliumsoft/Kalium5250, go 1.27.

## Known limitations
- pub400.com: connects and negotiates correctly, but the 5250 data stream it sends
  uses a non-standard format (unknown command byte 0x03 as WTD wrapper, orders with
  out-of-range addresses). Screen content does not render yet. The library correctly
  handles standard 5250 data streams.
- TLS: caller can pre-wrap Conn; Dial keeps a TLS field like Kalium3270 for symmetry.

## What's left to the builder
Exact 5250 field-attribute bit layout and command opcodes come from RFC 1205/2877
knowledge; verify against a real AS/400 or a synthetic 5250 host. Tests: synthetic-host
suite like Kalium3270's compatibility_test.go.
