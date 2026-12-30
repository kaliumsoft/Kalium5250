package kalium5250

import "errors"

// Field validation bits from the field attribute byte.
const (
	Trigger        byte = 1
	MandatoryEntry byte = 2
	MandatoryFill  byte = 4
)

var ErrValidation = errors.New("kalium5250: field validation failed")

func (s *screen) invalid(p int) error {
	s.cursor = p
	s.lock = LockValidation
	return ErrValidation
}

// checkEntry verifies mandatory-entry fields have been modified.
func (s *screen) checkEntry() error {
	for i, c := range s.buf {
		if c.isFA && c.fa&faMDT == 0 && c.fa&faProtected == 0 {
			// check for mandatory entry marker in low bits of attribute
			if c.fa&0x02 != 0 {
				return s.invalid(s.inc(i))
			}
		}
	}
	return nil
}

var _ = ErrValidation // reserved
