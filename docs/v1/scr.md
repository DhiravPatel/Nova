# Secrets (SCR-08, SCR-10)

## State
| Feature | State | Missing |
|---|---|---|
| SCR-08 Remind before the end | complete | |
| SCR-10 Master key | partly | see below |

**SCR-08.** 30, 7 and 1 days before the end, and after it. The owner is told; if they have left, the person of the project; if they have left as well, everybody who may see the secrets of this project, and nobody else. A secret without a project goes to those who may manage all secrets.

**SCR-10.** There: NOVA makes the key at the setup, only Core can read it, a key that does not fit is refused and said (`SCR-10-E1`), and every backup holds it, closed with the backup key. Missing: changing the key, binding it to the machine (TPM), a password at the start, a page that shows its state.
- Changing it is not a task of this module alone. IAM, ALR, AUD, DBS, EDT, INS, TRM and BKP seal values with the same key. Each has to offer "seal again", and all of it with the exchange of the file has to survive a cut of the power in the middle.
- TPM and a password at the start need an action of the privileged helper, or a change of the service, that chapter 3.5 does not name.

Tested: `go test ./internal/modules/scr`. Nothing of this on an installed package.
