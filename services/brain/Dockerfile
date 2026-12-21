# owletly-brain — NLU, reply generation, embeddings and Bengali voice scripts (contract §9, port 8090).
# Build:  docker build -t owletly-brain:dev services/brain
# Run:    docker run --rm -p 8090:8090 owletly-brain:dev
#         (add -e ANTHROPIC_API_KEY=... to enable Claude-phrased replies; templates work without it)
FROM python:3.12-slim

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PIP_NO_CACHE_DIR=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1

WORKDIR /app

# Dependencies first for layer caching; the 'llm' extra (anthropic SDK) is included so the image
# can use Claude when ANTHROPIC_API_KEY is provided at runtime. The heavy 'e5' extra is not.
COPY pyproject.toml README.md ./
COPY src ./src
RUN pip install '.[llm]' \
    && groupadd --system --gid 10001 owletly \
    && useradd --system --uid 10001 --gid owletly --no-create-home --shell /usr/sbin/nologin owletly \
    && rm -rf /app/src

USER 10001:10001

ENV OWLETLY_ENV=prod \
    OWLETLY_BRAIN_HOST=0.0.0.0 \
    OWLETLY_BRAIN_PORT=8090

EXPOSE 8090

HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
    CMD ["python", "-c", "import urllib.request,sys; sys.exit(0 if urllib.request.urlopen('http://127.0.0.1:8090/healthz', timeout=2).status == 200 else 1)"]

CMD ["owletly-brain"]
