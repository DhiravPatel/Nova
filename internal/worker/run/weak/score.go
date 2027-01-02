package weak

// Score is the base value of CVSS 3, also for the packages of the system
// (SEC-08).
func Score(vector string) (float64, bool) { return score(vector) }
