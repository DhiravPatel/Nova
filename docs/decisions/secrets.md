# Secrets: how values are kept and reach programs

Module `internal/modules/scr`, its work in the account `internal/worker/scr`, hand-over `internal/worker/run/unit/hand.go`, app `web/src/apps/secrets`.

## Keeping

- Every value is sealed with a key of the module, and that key with the master key of the server. Changing the master key (SCR-10) therefore writes one record anew, not all values.
- Lists and details never carry a value. One action does: `secrets.reveal`, after the name, a fresh sign-in and, for production, a reason. Its answer is
  not kept for the repetition of requests (`core.Action.Secret`). Of all other inputs, only a SHA-256 is kept.
- To recognise a value elsewhere (logs, files, the same value twice), NOVA keeps keyed prints of it and never compares readable text.

## Reaching a program

1. Core collects the values for the program at each start and hands them to the worker of the account over the private socket.
2. The worker gives them to the keeper of the program: through its standard input, or, when systemd starts the keeper, through a file in
   `/run/user/<uid>` that the keeper removes at once. This folder lies in memory. If there is none, the start is refused instead of using the disk.
3. The keeper starts the program with the variables, or places files in memory (0400) and names their paths. They go when the program ends.

So a value is never in a unit of systemd, never in an argument, and never on the disk in readable form.

Order in which a name counts: what NOVA decides itself (`PORT`, `HOST`), secrets and values of NOVA, the file `.env`, the surroundings of the account.

Checks: `hand_test.go` searches the unit, arguments and folders of a running program for the value.

## Limits, said openly

- Programs of the same Linux account can read each other's memory. Separation needs separate accounts.
- Terminals receive no secrets: everything typed there could otherwise read them unnoticed.
- `projects.variables.file` writes no secrets into the file and names them in a remark, because a file is one more readable copy and
  looking at a value has its own right and record.
- NOVA cannot see where else a value is used. Before a change it says so for values that a service outside issued.

## Changing a value everywhere (SCR-04)

The new value is stored beside the old one. The running programs that use it start again one after another, each must become ready. If one
fails, all return to the old value. The state is recorded before every step, so an interrupted change can be continued or taken back after a
restart of Core.
