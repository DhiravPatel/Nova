title: Alerts and who is told
app: alerts
module: ALR
words: notification, email, slack, telegram, warning, incident, monitoring, silence, mute

An alert says that something needs a person: a full disk, a service that failed, a backup that is missing. [Alerts](app:alerts) shows what is open, what was solved and who takes care.

? How do I get a message when something fails?

Open [Add a channel for alerts](do:alerts/channel), choose where the message goes, such as **Email**, **Telegram** or **Slack or Mattermost**, and choose **Save and send test**. A channel works once the test has arrived and was confirmed.

? How do I stop alerts during maintenance?

Use [Plan a quiet time](do:alerts/quiet). NOVA collects the alerts instead of sending them, and tells you at the end what is still broken.

? Why did I get no message when the server was down?

A server that has failed cannot send an alert. With the [sign of life](do:alerts/life), NOVA tells another place regularly that it is alive. If the sign stays away, that place tells you.

## Working on an alert

- **Take** tells the others that you look after it.
- **Postpone** hides it for a while. It comes back if the problem is still there.
- **Close alert** ends it and asks for a reason.

## Too many alerts

Open [Rules](do:alerts/rules). There you change a limit, choose **Calm**, **Normal** or **Strict**, or switch off a rule. Time until a critical alert is sent again if nobody takes it: {value:alr.repeat-critical-alerts}.
