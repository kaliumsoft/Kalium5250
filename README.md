# Kalium5250

A TN5250 / TN5250E client library in Go, for 5250 midrange sessions (AS/400, iSeries).

**Status: early.** Core library only: connect, negotiate TN5250E, render 5250 screens,
and send keyboard input. Partitions, IND$FILE transfers, printer sessions and NVT are
not yet implemented. It has not been run against a real AS/400 or iSeries.

## Library

```go
s, err := kalium5250.Dial(ctx, kalium5250.Config{
	Address: "host.example.com:23",
	Model:   0, // 0 (24x80, the default) or 1 (27x132)
	LUName:  "MYDEV",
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

## Example client

```
go run ./cmd/k5250 [-model 0|1] [-lu NAME] [-debug] host:port
```

Type text and press Enter to send. The screen is redrawn on each update.
`-debug` shows Telnet negotiation on stderr.

## License

Kalium5250 is dual licensed:

- [AGPL-3.0](LICENSE), free of charge, including for commercial use that
  complies with its terms.
- A [commercial license](COMMERCIAL.md), for use without the AGPL obligations.

Contributions need the [contributor agreement](CLA.md).
