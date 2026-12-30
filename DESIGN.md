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
- Goals: TN5250 negotiation over Telnet (TERMINAL-TYPE, BINARY, EOR, NEW-ENVIRON
  DEVNAME), TLS, the basic 5250 data stream, a field-aware keyboard, concurrent-safe
  Session, Updates channel, a terminal client.
- Non-goals (v1): enhanced (GUI) 5250, printer sessions, DBCS, file transfer, STARTTLS.

## Layout
- session.go: Config, Dial, Session and its keyboard methods
- telnet.go: option negotiation, 12A0 record header
- datastream.go: commands (each after ESC 0x04), WTD orders, read replies, save/restore,
  Query reply
- screen.go: buffer, format table, display attributes, snapshot
- keyboard.go: field editing and navigation, AID codes
- cmd/k5250: terminal client

## Constraints
- Immutable snapshot copies, mutex-guarded session state, write mutex for host writes,
  coalesced Updates channel.
- Host data is untrusted: bounded records, bounds-checked parsing, errors end the session.
- Dual licensed AGPL-3.0 + commercial.
- Module: github.com/kaliumsoft/Kalium5250, go 1.27.

## Known limitations
- Field control words (continued fields, cursor progression, self-check) are ignored.
- A field that wraps past the last screen position is truncated there.
- Extended attributes (WEA) and structured display orders (WDSF) are skipped.
