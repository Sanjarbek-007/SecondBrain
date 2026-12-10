FROM python:3.12-slim

# ffmpeg decodes Telegram voice notes (OGG/Opus); Tesseract does OCR with Uzbek (Latin + Cyrillic),
# Russian and English language data; libgomp1 is the OpenMP runtime llama.cpp uses.
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
       ffmpeg libgomp1 \
       tesseract-ocr tesseract-ocr-eng tesseract-ocr-rus tesseract-ocr-uzb tesseract-ocr-uzb-cyrl \
    && rm -rf /var/lib/apt/lists/*

# Docker Spaces run the container as user id 1000.
RUN useradd -m -u 1000 user
USER user
ENV HOME=/home/user \
    PATH=/home/user/.local/bin:$PATH \
    HF_HOME=/home/user/.cache/huggingface \
    PYTHONUNBUFFERED=1
WORKDIR $HOME/app

# CPU-only PyTorch first: the default PyPI wheel pulls in gigabytes of CUDA libraries.
RUN pip install --no-cache-dir torch==2.14.1 --index-url https://download.pytorch.org/whl/cpu
# Prebuilt CPU wheel of llama-cpp-python (building it from source takes a long time).
RUN pip install --no-cache-dir llama-cpp-python==0.3.35 --extra-index-url https://abetlen.github.io/llama-cpp-python/whl/cpu
COPY --chown=user requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt

# Download all models at build time, so a restart or wake-up does not download them again.
RUN python -c "\
from sentence_transformers import SentenceTransformer; \
from huggingface_hub import hf_hub_download, snapshot_download; \
SentenceTransformer('BAAI/bge-m3'); \
hf_hub_download('unsloth/gemma-4-E2B-it-GGUF', 'gemma-4-E2B-it-Q4_K_M.gguf'); \
snapshot_download('Kotib/uzbek_stt_v1')"

COPY --chown=user app.py .

EXPOSE 7860
CMD ["uvicorn", "app:app", "--host", "0.0.0.0", "--port", "7860"]
