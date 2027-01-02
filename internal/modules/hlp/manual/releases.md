title: Releases
app: releases
module: DEP
words: deploy, deployment, rollback, build, production, ci, go live, downtime, publish
view: normal

A release takes one commit of your project, builds it, checks it and then leads visitors to it. Open it with [Deployment Center](app:releases).

? How do I release my application?

Prepare it once with [Prepare a first release](do:releases/prepare). After that, [Release an application](do:releases/release) shows what will change before anything begins.

? How do I go back to the version before?

Choose [Go back to a former release](do:releases/back). The former version starts again with its settings. Data in the database stay as they are.

? Why did my release fail?

Open the run. The step that failed is open and names the likely cause. Visitors still see the former version, because a new one receives them only after it has proved that it works.

## After a release

NOVA watches the new version for {value:dep.watch-after-a-release} and compares it with the hour before. What happens if it is worse is set under **Switch and watch**.

## Automatic releases

A new version can go live without a click after every push. You set this up in the settings of the application.
