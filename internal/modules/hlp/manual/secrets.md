title: Secrets
app: secrets
module: SCR
words: password, key, token, env, environment, credential, vault, rotate, api key
view: normal

Passwords and keys lie encrypted on this server. Programs receive them when they start, and nobody has to see them. Open them with [Secrets](app:secrets).

? How do I give my program a password?

Choose [Store a secret](do:secrets/add), enter a name such as DATABASE_URL and the value, and choose the project it belongs to. The program finds it under this name after its next start.

? How do I change a secret without stopping everything?

Open it and choose **Change value**. Every running program that uses it starts again, one after another. If one does not work with the new value, all return to the old one.

? How do I bring in my .env file?

Choose [Take over an environment file](do:secrets/bring). Secret values go into the encrypted store, the others stay with the project.

## When somebody looks at a value

Only some roles may show a value. It is hidden again after {value:scr.hide-shown-values-after}, and it is recorded that somebody looked.
