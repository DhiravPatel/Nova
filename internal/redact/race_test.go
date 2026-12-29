//go:build race

package redact

// slack: the race detector makes everything several times slower.
const slack = 10
