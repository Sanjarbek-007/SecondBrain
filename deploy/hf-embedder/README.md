---
title: Second Brain Embedder
emoji: 🧠
colorFrom: purple
colorTo: gray
sdk: docker
app_port: 7860
pinned: false
---

# Second Brain embedder

BAAI/bge-m3 embeddings (1024 dimensions, normalized) over HTTP for the Second Brain Telegram bot.

- `GET /health`: status, model name and dimension. No key needed.
- `POST /embed` with header `X-Api-Key` and body `{"texts": ["..."]}`: returns `{"embeddings": [[...]]}` in the same order.

Required Space secret: `EMBED_API_KEY`. If the Space is private, callers also send `Authorization: Bearer <HF token>`.
