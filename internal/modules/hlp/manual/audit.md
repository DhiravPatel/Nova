title: The audit log
app: audit
module: AUD
words: history, who did, log, record, activity, trace, evidence, privacy
view: normal

The audit log records who changed what, when, from where and how it ended. Nobody can change an entry. Open it with [Audit log](app:audit).

? How do I find out who changed something?

Open [Audit log](app:audit) and use **Search the log**, or open an entry and choose **Show everything about this object**.

? Who can read the audit log?

Owners and Administrators see all entries. Everybody else sees what they did themselves, with [what I did](do:audit/mine).

? Can somebody change the log without being noticed?

Every entry carries a fingerprint that includes the one before it. [Check the audit log for changes](do:audit/check) reads all of them and says where something is missing or was changed.

## Keeping time and privacy

Entries stay for {value:aud.keep-entries}. An Owner changes this, and what happens with network addresses, under **Keeping time and privacy**.

Looking at something is recorded only where it matters, for example when a secret is shown.
