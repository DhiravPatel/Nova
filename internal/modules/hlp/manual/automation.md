title: Schedules and their runs
app: automation
module: AUT
words: cron, crontab, timer, job, task, nightly, recurring, schedule
view: normal

A schedule runs a command or calls an address at chosen times, keeps the output and tells you when it fails. Open it with [Automation](app:automation).

? How do I run a command every night?

Choose [Schedule a task](do:automation/new) and write the time in words, such as `every day at 03:00`, or in the classic form `0 3 * * *`. The page shows the next five times before you save.

? Why did my schedule not run?

Open the schedule. It may be paused, the run before may still have been working, or the server was off at that time. What then happens is decided under **If the server was off at a time**.

? How do I move my cron jobs to NOVA?

Open [the old tables](do:automation/tables) and choose **Take over** beside a job. The line stays in its table as a remark, so it can be given back at any time.

## When a run fails

Open [failed runs](do:automation/failed) and read the **Output**. With **Try it now** you test a change without waiting for the next time. A run is ended after {value:aut.time-limit-of-a-run} if you choose nothing else, and runs are kept for {value:aut.keep-runs}.
