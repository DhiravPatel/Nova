title: Logs
app: logs
module: LOG
words: journal, syslog, error, tail, grep, rotation, journalctl, messages

Programs write down what they do. [Logs](app:logs) brings the journal of the system, containers, projects and files together.

? How do I find the cause of an error in the logs?

Open [Show errors in groups](do:logs/errors). Equal errors stand together with their first and last time. Open one to see the entries around it.

? How do I search the logs?

Open [Search logs](do:logs/find). Words have to appear in the entry, `"exact words"` in this order, `-word` leaves entries out, and `field:value` looks into one field.

? Why do I see a mark instead of a word?

NOVA covers keys, tokens and passwords before a log leaves the server. The mark shows the kind. Nobody can switch this off. Change a secret that stood in a log, because others may have read it.

## Space

Logs are kept for {value:log.keep-logs}. Under [Storage](do:logs/storage) you see which log grows fastest.
