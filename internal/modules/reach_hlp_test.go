package modules

// Help (HLP). Nothing of it belongs to a project.
func init() {
	const text = "the manual and the texts of errors are the same for everybody"
	for _, n := range []string{"hlp.contents", "hlp.article", "hlp.search"} {
		rest[n] = mine(text)
	}
	rest["hlp.command"] = mine("it turns the input into words and looks nothing up")
	rest["hlp.error"] = mine("what happened before is read with the rights of the person: TestHLP06_T01_TheNumberLeadsToThePage in hlp")
	rest["hlp.report.prepare"] = mine("it only replaces names in the text that the person has typed: TestHLP08_NothingOfThisServerIsInAReport in hlp")
	rest["hlp.news"] = mine("news hold no objects, and only what the permissions of the person allow is listed")
	for _, n := range []string{"hlp.state", "hlp.view.set", "hlp.news.seen"} {
		rest[n] = mine(byPerson)
	}
}
