title: The load of the server
app: monitor
module: MON
words: cpu, ram, memory, load, slow, htop, top, process, kill, uptime, performance
view: normal

[System Monitor](app:monitor) shows how busy the server is, which programs cause it and what has changed.

? Why is my server slow?

Look at the first page: it says in one sentence what is short. Then open [programs](do:monitor/programs) to see who uses the most, and [what changed](do:monitor/changes) shortly before.

? Is it bad that the memory is almost full?

Usually not. Linux uses free memory as a file store and gives it back at once when a program needs it. [Explain the memory](do:monitor/memory) shows what is really in use.

? How do I end a program?

Choose it under [programs](do:monitor/programs), then **End program**. It is asked to save and to stop. **End at once** gives it no chance to save.

? How do I notice when my website is down?

Add a check under [address checks](do:monitor/checks). The questions come from this server. If the server itself is down, only a service outside can notice it.
