# Makes an environment with pip. "python -m venv" does the same, but it starts
# pip for it, which takes many times as long; here the file that Python brings
# along is only unpacked. Where a distribution keeps that file elsewhere, the
# usual way is taken.
import ensurepip, os, pathlib, sys, venv, zipfile

target = sys.argv[1]
wheels = sorted((pathlib.Path(ensurepip.__file__).parent / "_bundled").glob("pip-*.whl"))
venv.EnvBuilder(symlinks=True, with_pip=not wheels).create(target)
if wheels:
    minor = "%d.%d" % sys.version_info[:2]
    with zipfile.ZipFile(wheels[-1]) as z:
        z.extractall(os.path.join(target, "lib", "python" + minor, "site-packages"))
    python = os.path.join(target, "bin", "python")
    head = "#!" + python + "\n"
    if len(head) > 120 or " " in python:
        # The kernel reads only a short first line without spaces.
        head = "#!/bin/sh\n'''exec' \"" + python + "\" \"$0\" \"$@\"\n' '''\n"
    for name in ("pip", "pip3", "pip" + minor):
        path = os.path.join(target, "bin", name)
        with open(path, "w") as f:
            f.write(head + "import sys\nfrom pip._internal.cli.main import main\nsys.exit(main())\n")
        os.chmod(path, 0o755)
