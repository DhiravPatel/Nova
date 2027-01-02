title: Version control with Git
app: git
module: GIT
words: commit, push, pull, branch, merge, clone, github, gitlab, conflict, repository, undo

Git keeps every version of your files, so that you can look back and undo. [Git](app:git) shows it for your projects.

? How do I get a repository onto this server?

Choose [Fetch a repository](do:git/clone) and enter its address. For a private one, make a connection first under [Connections with code hosts](do:git/hosts).

? How do I undo something in Git?

Open **Safety copies**. NOVA keeps the state before every step that could lose something, for {value:git.safety-points}. A commit can also be taken back: if it was sent already, NOVA records the opposite and deletes nothing.

? What do I do with a conflict?

Both sides have changed the same place. Open the file, choose **My version**, **Other version** or both, and finish. You can go back to the state before at any time.

## Secrets in a commit

NOVA looks at each commit before it is made. A secret that was sent once has to be changed at its provider: deleting it does not help, because copies of the history exist.
