package kalium5250

import "errors"

// Errors returned by keyboard actions.
var (
	ErrLocked       = errors.New("kalium5250: keyboard locked")
	ErrProtected    = errors.New("kalium5250: protected position")
	ErrNumeric      = errors.New("kalium5250: numeric field")
	ErrOverflow     = errors.New("kalium5250: no room to insert")
	ErrUnmappable   = errors.New("kalium5250: character not in the code page")
	ErrNotSupported = errors.New("kalium5250: not supported in this session")
	ErrRange        = errors.New("kalium5250: out of range")
	ErrClosed       = errors.New("kalium5250: session closed")
)
