from datetime import UTC, datetime

from fastapi import FastAPI

app = FastAPI(title="{{title|json}}")


@app.get("/")
def hello() -> dict[str, str]:
    return {"message": "Hello from your own server.", "time": datetime.now(UTC).isoformat()}


@app.get("/health")
def health() -> dict[str, str]:
    """Answers as long as the service can do its work."""
    return {"status": "ok"}
