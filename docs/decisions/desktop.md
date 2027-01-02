# Desktop and settings

## One page writes the arrangement (DSK-06)
Each open page has a mark. Core knows which page of a person was active last, and refuses an arrangement from any other one with `DSK-ELSEWHERE`. Without this, two open tabs would overwrite each other every second. A page that is left says so and can take over again. "Keep both" gives a tab an arrangement of its own, which lives in that tab and is never sent.

## A damaged arrangement is no empty desktop (DSK-06-E2)
Core and the page both check what was stored. Single bad parts are left out. If nothing of the windows can be read, the person gets a clean desktop, hears it, and chooses among the last five arrangements. New fields keep `v: 1`, so an older page can read what a newer one has stored; a field it does not know is lost when it stores.

## What a template may contain (DSK-05)
The standard workspace of a project is written by one person and opened by others. It goes through the same checks as a stored arrangement, and a terminal in it keeps nothing but its project. So no command of a colleague waits in a window. Core refuses a template that holds something like a secret.

## Accent colours are calculated (DSK-10)
Any colour can be chosen. `web/src/sdk/colour.ts` derives a text colour, a fill and a tint from it that keep 4.5 to 1 (7 to 1 in the theme with strong contrast). The colours of warnings and errors are never derived.

## Background pictures
They lie in the database that may be lost and not in the records, because nobody wants 5 MB for each person in every backup. SVG is refused, since it can contain programs. The kind is read from the content and not from the name.

## Shortcuts (DSK-14)
The printed letter counts. The place of a key counts only if it prints no Latin letter or digit. Locking and the way out of a terminal or preview cannot be given away.

## Modules that cannot be switched off (SET-06)
Sign-in, rights, settings, security, the audit log, alerts, copies, updates and the interface for programs. The specification names the first ones; the others are added, because with one click nobody should lose a warning or the way back. Every wish is checked in the kernel, also those that one module sends to another, so that hiding a window is not the protection.
Switching off stops only background work that nobody relies on. What exists, such as containers, databases, certificates and restarts of projects, keeps running and is looked after.

## Putting back (SET-05, SET-10)
The server makes a plan, the person sees it, and the wish carries the mark of exactly this plan. If anything changed in between, it is refused. Light settings need no confirmation, as the specification says. If an important one is among them, it is confirmed like a change by hand, because otherwise "put back" would be a way around it.
A copy of the area is made first; ten are kept for each person and ten for the server. What could lock people out is left out unless it was chosen: addresses that are never blocked, the second factor, and the limits of a session on a public address (`connection` in `internal/modules/set/back.go`).

## Zone of the device (SET-07)
Without an own choice, times follow the zone that the device had when the person first used it. A new zone is asked about and not followed. Months are written as words; the form with the year first always has the year, so that `05-04` never appears.

## Core may be away while the page stays connected
The web part is a program of its own, so the connection of the browser survives a restart of Core. Only the streams through Core end. They end with the code PART-UNAVAILABLE and the part `core`, and the interface opens those again that show a state (`follow`). Without this, a list stood still after an update of Core and looked up to date.

A stream that is an act of its own, such as a terminal or an upload, is never opened again by itself.
