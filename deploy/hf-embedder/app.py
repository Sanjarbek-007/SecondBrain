"""Embedding API for the Second Brain bot.

Runs BAAI/bge-m3 (multilingual: Uzbek, Russian, English, ...) on CPU and returns
normalized 1024-dimension vectors, so cosine distance in pgvector works directly.

Endpoints:
  GET  /health  -> {"status": "ok", "model": ..., "dim": 1024}  (no key needed; also wakes a sleeping Space)
  POST /embed   -> body {"texts": ["...", ...]}, header X-Api-Key: <EMBED_API_KEY>
                   returns {"model": ..., "dim": 1024, "embeddings": [[...], ...]} in the same order as texts

The Space is reachable from the internet, so /embed always requires EMBED_API_KEY
(set it as a Secret in the Space settings). The app refuses to start without it.
"""

import hmac
import logging
import os
import threading
import time

import torch
from fastapi import FastAPI, Header, HTTPException
from pydantic import BaseModel
from sentence_transformers import SentenceTransformer

MODEL_NAME = os.getenv("MODEL_NAME", "BAAI/bge-m3")
API_KEY = os.getenv("EMBED_API_KEY", "")
MAX_TEXTS = 64  # per request; the Go client sends batches of 32
MAX_TEXT_CHARS = 8000  # the bot's chunks are ~1200 characters
MAX_SEQ_LENGTH = int(os.getenv("MAX_SEQ_LENGTH", "1024"))  # tokens; longer input is truncated

logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
log = logging.getLogger("embedder")

if not API_KEY:
    raise RuntimeError("EMBED_API_KEY is not set: add it as a Secret in the Space settings")

torch.set_num_threads(os.cpu_count() or 2)

log.info("loading %s", MODEL_NAME)
model = SentenceTransformer(MODEL_NAME, device="cpu")
model.max_seq_length = MAX_SEQ_LENGTH
# Encoding one text at startup gives the dimension and warms the model up.
DIM = len(model.encode("warmup", normalize_embeddings=True))
log.info("model ready: dim=%d max_seq_length=%d threads=%d", DIM, MAX_SEQ_LENGTH, torch.get_num_threads())

# The CPU is small: run one encode at a time instead of letting requests fight over cores.
encode_lock = threading.Lock()

app = FastAPI(title="Second Brain embedder", docs_url=None, redoc_url=None, openapi_url=None)


class EmbedRequest(BaseModel):
    texts: list[str]


class EmbedResponse(BaseModel):
    model: str
    dim: int
    embeddings: list[list[float]]


@app.get("/")
@app.get("/health")
def health():
    return {"status": "ok", "model": MODEL_NAME, "dim": DIM}


# A plain `def` endpoint: FastAPI runs it in a worker thread, so the event loop stays free.
@app.post("/embed", response_model=EmbedResponse)
def embed(request: EmbedRequest, x_api_key: str = Header(default="")):
    if not hmac.compare_digest(x_api_key.encode(), API_KEY.encode()):
        raise HTTPException(status_code=401, detail="invalid api key")

    texts = request.texts
    if len(texts) == 0:
        raise HTTPException(status_code=422, detail="texts is empty")
    if len(texts) > MAX_TEXTS:
        raise HTTPException(status_code=413, detail=f"at most {MAX_TEXTS} texts per request")
    for index, text in enumerate(texts):
        if not text.strip():
            raise HTTPException(status_code=422, detail=f"text {index} is empty")
        if len(text) > MAX_TEXT_CHARS:
            raise HTTPException(status_code=413, detail=f"text {index} is longer than {MAX_TEXT_CHARS} characters")

    started = time.monotonic()
    with encode_lock:
        vectors = model.encode(texts, batch_size=16, normalize_embeddings=True, convert_to_numpy=True)
    log.info("embedded %d texts in %.2fs", len(texts), time.monotonic() - started)

    return EmbedResponse(model=MODEL_NAME, dim=DIM, embeddings=vectors.tolist())
