title: Previews and open ports
app: previews
module: PRV
words: localhost, port, development server, share, tunnel, 3000, exposed

A preview shows a program that runs on this server, without opening its port to the internet. Open it with [Previews](app:previews).

? How do I see my program in the browser?

Start it in its project, then choose it under **Ports**. NOVA shows it in a window or in a browser tab.

? How do I show a preview to somebody else?

Choose **Share** at the preview. The link ends by itself; the longest time is {value:prv.longest-shared-preview}. It also ends when the program stays off for ten minutes.

? Which ports are open to the internet?

[Open to the internet](do:previews/world) lists the programs that somebody outside may reach. A database should never be among them.

? Why can I not open a second program on port 3000?

Only one program can use a port at a time. **Who has this port?** names it. Then stop it, or choose another port for your project.
