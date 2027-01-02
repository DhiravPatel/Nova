package modules

// How the actions of the Security Center that decide themselves are tried.
func init() {
	for _, name := range []string{"security.signins.mine", "security.signins.other"} {
		rest[name] = mine("only the person whose sign-in it is can answer: TestSEC07_T01_T03 in sec")
	}
}
