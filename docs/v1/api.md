# Interface for programs and the companion `nova` (API-01, 02, 05, 07)

Page: Interface (Settings, Interface for programs). Reasons: `docs/decisions/programs.md`.

## State
| Feature | State | What is missing |
|---|---|---|
| API-01 Read and try out the interface | complete | No link "do this by interface" in the menus of other applications. Instead the tab *What you just did* opens the function of the last button, filled in. Explanations of terms need HLP. |
| API-02 Use the command-line companion | complete | Linked servers of FLT do not exist yet; each server is signed in to by itself. |
| API-05 Repeat safely and respect limits | complete | – |
| API-07 Change without breaking | complete | – (the first description is kept with the first release, see below) |

Trials on an installed package: `web/e2e-real/access.spec.ts`, not yet run.

## Actions
All are reading only, for every signed-in person and every token.

| Action | What it gives |
|---|---|
| `api.about` | version, server, person, rights of the token, limit |
| `api.describe` | OpenAPI 3.1, made from the registered actions |
| `api.functions.list`, `api.functions.get` | the reference; `get` also has fields, errors and which fields name an object |
| `api.objects.list` | real objects for a field, only those that the person sees |
| `api.enough` | the narrowest right for one request, tried with the code that decides about real ones |
| `api.uses.list` | tokens that used functions that end or are on trial |

Addresses: `POST /api/v1/wish/<function>`, `GET /api/v1/down/…`, `POST /api/v1/up/…`, with `Authorization: Bearer`. A request with a token never uses a cookie. Records: `api_use` (counts only), marks of repeated requests are in the kernel. Events: none. Helper operations: none.

## Companion
`nova sign-in https://…` shows a code; the person types it in Account, Access tokens, *Sign in the command line*. The companion proves with a secret that it never sent that it is the one that waits. The result is an ordinary access token without the right to make further ones. Links are in the settings folder of the account (`~/.config/nova` on Linux), readable only for it. Inside of scripts it never asks: it ends with a number and a sentence (`nova help`).

## A release
```
go run ./tools/release interface -version 1.0.0 -keep    # before the tag; commit the file
go run ./tools/release interface -version 1.0.0          # at the tag, done by the workflow "release"
```
The first keeps the description in `internal/modules/api/released`, but only if nothing broke since the release before within the same main version. The second stops the release if that comparison fails, if the file is missing, or if it is not the description of the version that is built. Early versions (`1.0.0-beta.1`) are compared and keep nothing. The same test (`TestAPI07_T06_…`) runs with all others against the newest kept description and fails for every function, field or right that would break a program of today. The way out is to keep the old form, set `Ends` at the action, and list it under `Retired` after twelve months at the earliest.
