# Help

**The manual is compiled in.** It fits the version, works without the internet, and the tests can compare it with the code. A label in bold, a link and a value in an article are checked against the product, so a renamed button breaks the build and not the reader.

**Explanations lie beside the application** (`help.json`) and name a part by the key of its text, not by a selector. Who renames or removes the text notices it in the test. A part that cannot be seen now gets a dash instead of a number.

**A command is built, not looked up.** `hlp.command` uses only what the browser sent. It reads neither files nor other modules, so it can never tell more than the person already said, and it needs no rights of its own. Secrets become placeholders, values are quoted for the shell, control characters are refused. An action without an honest counterpart has none; the page says nothing then.

**A command waits at the prompt and never runs by itself.** It is handed over in the memory of the page and never in an address, so no link can place one.

**Nothing is sent.** Core opens no connection for help. A report is text that the person reads completely, and then opens in their own browser or stores as a file. The package of facts is cleaned once by UPD and again by help, because names can have been added since. If the list of names cannot be read, no report is made: an incomplete list would look like a clean text.

**Words of a security hole stop the public way.** That can hit a harmless report. It costs one more step, while the opposite mistake publishes a hole.

**The places for reports are empty** until the owner of the project decides them. An invented address would send confidential reports to strangers.

**The calm view hides only what has a visible way back.** Columns disappear only if they are rare on small screens as well and do not look like a warning or a cost; a button above the table names how many. Views never touch rights.

**"More" is counted in the browser**, as a number made from the place and without its words, because a heading can contain a name.

**Texts of the specification speak about "the person".** The page of an error turns them into "you". Causes of PRM stay as they are: there the person is mostly somebody else.
