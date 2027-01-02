title: When a device or a password is lost
words: locked out, forgot password, recovery code, lost phone, lost key, cannot sign in, recover

You can sign in with any method that is still left: another passkey, your password with the authenticator app, or your password with a recovery code.

? I lost my phone. How do I get in?

Use a recovery code in place of the code from the app. Each one works once. Then open [Manage sign-in methods](do:account/methods), remove the lost device, add a new one and create new codes.

? I lost everything. Who can help me?

An Owner or Administrator can invite you again from [People](app:people). Your projects and files stay.

? I am the only Owner and locked out. What now?

Connect to the server by SSH, or open the console of your provider, and run `sudo nova recover`. It removes all sign-in methods of the Owner and gives you a new code. Programs, projects and terminals keep running.

## When somebody else may have the device

1. Open [Sessions](do:account/sessions) and end every session that is not yours.
2. Open [Manage sign-in methods](do:account/methods) and remove the passkey of the device.
3. Change your password and create new recovery codes.
4. If you are not certain what happened, an Owner can use [Sign everyone out at once](do:account/emergency).
