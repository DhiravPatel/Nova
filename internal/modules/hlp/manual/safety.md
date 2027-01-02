title: How NOVA protects you from mistakes
words: undo, confirm, confirmation, revert, danger, accident, delete, timer, safety

NOVA weighs each action. The more it can break, the more it asks.

- What can be undone happens at once, with **Undo** in the message.
- What interrupts something says beforehand who is affected.
- What deletes for good asks for the name of the thing.
- What concerns the whole server asks who you are once more.

? How do I undo my last change?

Choose **Undo** in the message that appears. Later, many applications keep the state before: the trash in [Files](app:files), safety copies in [Git](app:git), former releases in [Releases](app:releases).

? Why do I have to confirm from a new connection?

A change to SSH, the firewall or the address of NOVA can lock you out. A connection that is open already proves nothing. If the confirmation does not arrive in time, the old state returns by itself.

? Why does NOVA ask for my passkey again?

So that nobody else can do something important in a browser that you have left open. The answer counts for {value:iam.validity-of-an-identity-check}.
