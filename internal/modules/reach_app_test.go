package modules

// How the actions of the App store that decide themselves are tried, and why
// some fields name no object.
func init() {
	rest["store.data.fetch"] = mine("the pass belongs to one person and session; TestAPP04_T02_SavingTheData in app tries it")
	for why, l := range map[string][]string{
		"an entry of the store, which is the same for everybody": {"store.install entry"},
		"a text or a choice": {"store.file.set file", "store.update file", "store.follow follow"},
		"looked up only among the copies of this application": {"store.update.back copy", "store.restore copy"},
	} {
		for _, n := range l {
			inside[n] = why
		}
	}
}
