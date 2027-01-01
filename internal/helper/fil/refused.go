package fil

// Refused says why a file is never handed over by the helper, or "". The Log
// Center asks it before it reads a file that was added (LOG-07).
func Refused(p string) string { return refused(p) }
