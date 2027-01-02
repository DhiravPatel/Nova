title: Your account and how you sign in
app: account
module: IAM
words: passkey, password, 2fa, login, session, token, logout, authenticator, totp, security key

Your account holds the ways in which you sign in, the browsers in which you are signed in, and the tokens that programs use in your name. Open it with [Your account](app:account).

? How do I add a passkey?

Open [Manage sign-in methods](do:account/methods) and choose **Add passkey**. Your device then asks for your fingerprint, face or code. A copied page cannot steal a passkey, so it is the safest way.

? What do I do when I do not recognise a session?

Open [Sessions](do:account/sessions), choose **End session**, then change your password. Commands in terminals keep running on the server.

? How do I change my password?

Open [Change password](do:account/password). A new password needs at least {value:iam.shortest-password} characters. If you have a passkey, you can also work without a password.

## Recovery codes

Recovery codes let you in when your device is lost. Create them with [Create recovery codes](do:account/recovery), and keep them somewhere else than on that device. New codes replace the old ones. More is in [When a device or a password is lost](article:lost-device).

## Access tokens

A token lets a program work here in your name, with only the rights that you choose and for a limited time. Create one for each program with [Create an access token](do:account/tokens), so that you can revoke one without stopping the others. NOVA stores only a fingerprint and shows the token once.

## How long you stay signed in

A session ends after some time without activity, and in any case after a longest time. An Owner sets both under **Session limits**. Time without activity until the screen locks: {value:iam.lock-the-screen-after}. Programs, builds and file transfers go on meanwhile.
