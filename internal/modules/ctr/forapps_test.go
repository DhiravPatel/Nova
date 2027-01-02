package ctr

import "testing"

func TestAPP04_E1_NamesInVariables(t *testing.T) {
	for value, want := range map[string]bool{
		"postgres://u:p@feeds-db-1:5432/x": true, "feeds-db-1": true, "a,feeds-db-1": true,
		"feeds-db-10": false, "my-feeds-db-1": false, "feeds-db-1.example.org": false, "": false,
		"feeds-db-10 or feeds-db-1": true,
	} {
		if got := namesHost(value, "feeds-db-1"); got != want {
			t.Errorf("%q: %v", value, got)
		}
	}
	if namesHost("anything", "") {
		t.Error("an empty name is everywhere")
	}
}
