# The format of copies, version 1

What NOVA stores at a target of the backup, in enough detail to write a reader without its source. The program `nova-copies` (`cmd/nova-copies`)
is such a reader; it needs only the objects in a folder and the twelve words.

## Objects

Every target holds the same kinds of objects, below a prefix that the person chose. An object is written once and never changed.

| Name | Content |
|---|---|
| `keys/<key id>.json` | the key of the copies, closed with the words of the people |
| `packs/<2 hex>/<32 hex>` | pieces of contents |
| `lists/<2 hex>/<32 hex>` | pieces of lists of files, in the same form as packs |
| `index/<32 hex>` | which pieces lie in which pack |
| `copies/<time>-<8 hex>` | the description of one copy, e. g. `20261230t020000z-1a2b3c4d`; written last, so what can be seen is complete |

## Methods

- Encryption: XChaCha20-Poly1305. A *closed* value is a random nonce of 24 bytes followed by the encrypted value with its tag of 16 bytes. Additional
  data, given as *at* below, binds it to its place.
- Derivation of keys: HKDF with SHA-256 (RFC 5869); for a password first Argon2id.
- Names of pieces: HMAC-SHA-256, cut to 16 bytes.
- Compression: Zstandard. A *packed* value is one byte and a content: 0 = as it is, 1 = a Zstandard frame.

## The key

The twelve words are BIP-39 (English list): 128 bits and a checksum of 4 bits. The object `keys/<id>.json`:

`{"format":1, "id":"<16 hex>", "at":…, "salt":<base64, 16 bytes>, "password":bool, "argonTime":…, "argonKB":…, "closed":<base64>}`

1. `in` = the 16 bytes of the words. With a password: `in` ‖ Argon2id(password, salt, argonTime, argonKB, 1 thread, 32 bytes).
2. `K` = HKDF(secret `in`, salt `salt`, info `nova copies: key of people`, 32 bytes).
3. `master` (32 bytes) = open `closed` with `K`, *at* = the name of the object.
4. `contents` = HKDF-Expand(master, `nova copies: contents`, 32) opens everything else.
   `naming` = HKDF-Expand(master, `nova copies: names of pieces`, 32).

There can be several keys, because a new one is used after the old one was seen by strangers. Whatever does not open with one key belongs to another.

## Pieces and packs

A content is divided into pieces of 256 KB to 4 MB, at places that depend on the content and on the key (a reader need not know how). The name of
a piece is HMAC(naming, content). It is stored as closed(packed(content)), *at* = `piece <name in hex>`.

A pack is: the text `NOVA-COPY-1\n`; closed pieces one after the other; the closed list `[{"id","off","len"}]`, *at* = `list of <object name>`;
the length of this closed list in 4 bytes, little endian. `off` counts from the beginning of the object.

After opening a piece, compute its name again and compare.

## Index, copies and lists

Both are the text `NOVA-COPY-1\n` and closed(packed(JSON)), *at* = the name of the object.

- Index: `[{"name":<pack>, "size", "at", "pieces":[{"id","off","len"}]}]`. All index objects together count. If one is lost, the lists at the end of the
  packs say the same.
- Copy: `{"id","at","ended","server","name","arch","nova","plan","note","why","raw","new","parts":[…]}`. A part is `{"kind","id","name","dir","account",
  "files","bytes","list":[{"first":<path>,"id":<piece>,"n":<lines>}],"changed","failed","tables","detail"}`.

The pieces of `list`, one after the other, are lines of JSON, one for each file, sorted by path; everything below a folder directly follows it:

| Field | Meaning |
|---|---|
| `p` | path below `dir`; text, or `{"b":<base64>}` if it is not valid UTF-8 |
| `k` | `file`, `folder` or `link` |
| `m`, `t`, `s` | permission bits, time of the last change in nanoseconds since 1970, size |
| `l` | where a link points |
| `c` | names of the pieces whose contents, one after the other, are the file |
| `d` | true for very large files: the pieces in `c` contain the 16-byte names of the real pieces, one after the other |
| `x` | `sqlite`: the content is a consistent copy that the database made of itself |
| `ch` | the file was changed while it was read |
| `e` | the content is not in the copy, and why |
| `v` | for NOVA: recognises an unchanged file |

A list is only trusted because it was opened with the key; a reader should nevertheless never write outside of the folder that it was told.

## Order

A run stores packs, then the index, then the copy. Cleaning writes a new index first, then deletes the old one, then packs that no copy has needed
for a day. At every moment, whoever reads the target finds all pieces of every copy that can be seen there.
