package utils

type loggedError struct{ err error }

func (e *loggedError) Error() string { return e.err.Error() }
func (e *loggedError) Unwrap() error { return e.err }
func MarkErrorLogged(err error) error {
	if err == nil || IsErrorLogged(err) {
		return err
	}
	return &loggedError{err}
}
func IsErrorLogged(err error) bool {
	for err != nil {
		switch v := err.(type) {
		case *loggedError:
			return true
		case interface{ Unwrap() []error }:
			children := v.Unwrap()
			if len(children) == 0 {
				return false
			}
			for _, child := range children {
				if !IsErrorLogged(child) {
					return false
				}
			}
			return true
		case interface{ Unwrap() error }:
			err = v.Unwrap()
		default:
			return false
		}
	}
	return false
}
