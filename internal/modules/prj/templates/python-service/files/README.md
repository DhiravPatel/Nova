# {{title}}

A small web service with [FastAPI](https://fastapi.tiangolo.com).

```sh
python3 -m venv .venv
.venv/bin/pip install -r requirements.txt     # exactly these versions
.venv/bin/uvicorn main:app --reload           # start, and start again after every change
```

| Address | Answer |
|---|---|
| `/` | a greeting |
| `/health` | `{"status":"ok"}` while the service works |
| `/docs` | the description of all addresses, made from the code |

`requirements.in` names what the service needs, `requirements.txt` the exact versions with their checksums.
Write the second one anew with `pip-compile --generate-hashes requirements.in`.
