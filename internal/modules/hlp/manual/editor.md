title: The editor
app: editor
module: EDT
words: code, text, vscode, ide, format, draft, save, syntax, config

The [Editor](app:editor) opens single files and whole folders as projects.

? Where is my text after the browser was closed?

Unsaved text is kept as a draft for 30 days, in this browser and, encrypted, on the server. Open [unsaved texts](do:editor/drafts). Files that you changed with raised rights have no draft.

? What does “changed on the server” mean when I save?

Somebody or some program has changed the file since you opened it. Compare both versions, then choose **Keep yours** or **Take from server**.

? How do I change a file that belongs to the system?

Open it and choose **Change with raised rights**. NOVA tests known settings files first, and keeps the old version.

## Saving

Files are saved to the disk when you ask for it. Automatic saving is {value:edt.automatic-saving}; you change it in the settings of the editor.

## Help with a language

Error marks, proposals and renaming come from a language helper. It needs memory, so NOVA asks before it starts one on a small server. It also runs tools of the project, so the project has to be trusted first.
