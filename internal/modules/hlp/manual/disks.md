title: Disks and free space
app: disks
module: STO
words: full, space, storage, du, df, clean, swap, mount, partition, no space left on device

[Disks](app:disks) shows how full each disk is, what fills it and how long the space will last.

? What do I do when a disk is full?

Open [Rescue a full disk](do:disks/rescue). **Release the reserve** gives you room at once and deletes nothing of yours. Below it stand the quickest ways to gain space.

? How do I find out what takes the space?

Open [what takes the space](do:disks/map). NOVA counts in the background with low priority and then shows the folders by size or by growth.

? What may I delete safely?

Open [Clean up disks](do:disks/clean) and begin with **Harmless**. That holds only what programs make again by themselves. Every level above shows each thing before it goes.

## Swap space

Swap space is slow memory on the disk. On a small server it catches short peaks that would otherwise end a program. If it is used all the time, the server has too little memory. You find it under [swap space](do:disks/swap).

## Warnings

NOVA warns at {value:sto.warn-at} used space.
