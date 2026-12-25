#!/usr/bin/env bash
# Score ONE model file with the provider scorecard, served by the same llama.cpp container as production and limited
# like a server profile (deploy/ai/profiles/*.env: threads, CPUs, memory). Records the server's peak memory.
# kb/runbooks/ai-models.md §4. Runs on the dev machine or on the server; the model file must already be fetched.
#
#   deploy/ai/eval-model.sh <profile> <model-file> [label] [-- <scorecard args>]
#   deploy/ai/eval-model.sh vps-8gb Qwen3.5-2B-Q4_K_M.gguf qwen3.5-2b@vps-8gb -- --keep-text
#
# Environment:
#   OWLETLY_MODELS_DIR    model directory (default deploy/ai/models, git-ignored; /srv/owletly/models on the server)
#   OWLETLY_EVAL_PORT     loopback port for the scorecard (default 18181; the production service publishes none)
#   OWLETLY_EVAL_CPUSET   pin the container to these host CPUs (e.g. 8-10): a slower-core proxy for VPS vCPUs
#   OWLETLY_EVAL_OUT      where the JSON goes (default services/brain/out, git-ignored)
#   OWLETLY_EVAL_SCORECARDS  record the run for Git instead (beta D3): the JSON goes to
#                         <dir>/<YYYY-MM-DD>-<label>/<label>.json, --keep-text is added, and REVIEW.md is written next
#                         to it for the Bangla reviewer (python -m owletly_brain.scorecards new-review); the server run:
#                         OWLETLY_EVAL_SCORECARDS=services/brain/scorecards (kb/runbooks/ai-models.md §4.6)
#   BRAIN_PY              python with owletly-brain installed (default services/brain/.venv/bin/python)
#   OWLETLY_EVAL_VARIANT  own = the file is a release of Owletly's own model (beta D5, D-1693): scored through the brain's
#                         selfhosted_own backend and stamped meta.variant=own with OWLETLY_EVAL_COMPARE_TO
#                         (<run>/<file>.json: the current path's committed scorecard) for the adapter gate
#                         (kb/runbooks/ai-models.md §8.7 step 8); default base
#
# The container joins a private eval network (owletly-ai-eval) and its own compose project, so it never touches a
# running stack. It is stopped and removed at the end, also on failure.
set -euo pipefail

usage() {
  echo "usage: $0 <profile> <model-file> [label] [-- <scorecard args>]" >&2
  exit 2
}
[[ $# -ge 2 ]] || usage
profile=$1
model=$2
shift 2
label="${model%.gguf}@${profile}"
if [[ $# -gt 0 && $1 != -- ]]; then
  label=$1
  shift
fi
[[ $# -gt 0 && $1 == -- ]] && shift
extra=("$@")

variant=${OWLETLY_EVAL_VARIANT:-base}
backend=selfhosted
variant_meta=()
case $variant in
  base) ;;
  own)
    [[ ${OWLETLY_EVAL_COMPARE_TO:-} =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}[A-Za-z0-9._@-]*/[A-Za-z0-9._@-]+\.json$ ]] || {
      echo "OWLETLY_EVAL_VARIANT=own needs OWLETLY_EVAL_COMPARE_TO=<run>/<file>.json (the current path's committed scorecard)" >&2
      exit 2
    }
    backend=selfhosted_own
    variant_meta=(--meta variant=own --meta "compare_to=$OWLETLY_EVAL_COMPARE_TO") ;;
  *) echo "OWLETLY_EVAL_VARIANT must be base or own" >&2; exit 2 ;;
esac

root=$(cd "$(dirname "$0")/../.." && pwd)
env_file="$root/deploy/ai/profiles/$profile.env"
[[ -f $env_file ]] || { echo "no profile $env_file" >&2; exit 2; }
models=${OWLETLY_MODELS_DIR:-$root/deploy/ai/models}
[[ -f $models/$model ]] || { echo "no model file $models/$model (deploy/ai/fetch-model.sh)" >&2; exit 2; }
port=${OWLETLY_EVAL_PORT:-18181}
out_dir=${OWLETLY_EVAL_OUT:-$root/services/brain/out}
py=${BRAIN_PY:-$root/services/brain/.venv/bin/python}
safe_label=$(tr -c 'A-Za-z0-9._@-' '_' <<< "$label" | sed 's/_$//')
if [[ -n ${OWLETLY_EVAL_SCORECARDS:-} ]]; then
  out_dir="$OWLETLY_EVAL_SCORECARDS/$(date +%F)-$safe_label"
  [[ -e $out_dir/REVIEW.md ]] && { echo "$out_dir/REVIEW.md exists: a reviewed run is never overwritten" >&2; exit 2; }
  keep=0
  for a in ${extra[@]+"${extra[@]}"}; do [[ $a == --keep-text ]] && keep=1; done
  [[ $keep == 1 ]] || extra+=(--keep-text) # the reviewer reads every accepted answer (ai-models.md §4.3)
fi
json="$out_dir/$safe_label.json"
[[ -n ${OWLETLY_EVAL_SCORECARDS:-} ]] || mkdir -p "$out_dir" # a run folder appears only with its scorecard in it
model_sha=$(sha256sum "$models/$model" | cut -d' ' -f1)

project=owletly-ai-eval
network=owletly-ai-eval
docker network inspect "$network" >/dev/null 2>&1 || docker network create "$network" >/dev/null

override=$(mktemp -d)
trap 'docker compose -p "$project" --env-file "$env_file" -f "$root/deploy/ai/compose.ai.yml" -f "$override/eval.yml" down --remove-orphans >/dev/null 2>&1 || true; rm -rf "$override"' EXIT
{
  echo "services:"
  echo "  llm:"
  echo "    ports: [\"127.0.0.1:${port}:8080\"]"
  [[ -n ${OWLETLY_EVAL_CPUSET:-} ]] && echo "    cpuset: \"${OWLETLY_EVAL_CPUSET}\""
  echo "    restart: \"no\""
} > "$override/eval.yml"

compose=(docker compose -p "$project" --env-file "$env_file" -f "$root/deploy/ai/compose.ai.yml" -f "$override/eval.yml")
export OWLETLY_LLM_MODEL_FILE=$model OWLETLY_MODELS_DIR=$models OWLETLY_NETWORK=$network
"${compose[@]}" up -d llm >/dev/null
cid=$("${compose[@]}" ps -q llm)

echo "eval: $label — waiting for the model to load (profile $profile${OWLETLY_EVAL_CPUSET:+, cpuset $OWLETLY_EVAL_CPUSET})"
for _ in $(seq 1 300); do
  curl -fsS "http://127.0.0.1:$port/health" >/dev/null 2>&1 && break
  if [[ $(docker inspect -f '{{.State.Running}}' "$cid") != true ]]; then
    docker logs --tail 30 "$cid" >&2
    echo "the model server stopped (see the log above)" >&2
    exit 1
  fi
  sleep 1
done
curl -fsS "http://127.0.0.1:$port/health" >/dev/null || { echo "model server not healthy after 300 s" >&2; exit 1; }
build=$(curl -fsS "http://127.0.0.1:$port/props" | "$py" -c 'import json,sys; print(json.load(sys.stdin).get("build_info",""))' || true)
pid=$(docker inspect -f '{{.State.Pid}}' "$cid")
limits=$(docker inspect -f '{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}' "$cid")

# the same llama.cpp server either way; the own model is scored through its own backend id (selfhosted_own)
OWLETLY_BRAIN_SELFHOSTED_BASE_URL="http://127.0.0.1:$port/v1" \
OWLETLY_BRAIN_SELFHOSTED_OWN_BASE_URL="http://127.0.0.1:$port/v1" OWLETLY_BRAIN_SELFHOSTED_OWN_MODEL=owletly-local \
"$py" -m owletly_brain.scorecard \
  --backend "$backend" --label "$label" --json "$json" \
  --meta "profile=$profile" --meta "model_file=$model" --meta "model_sha256=$model_sha" --meta "cpuset=${OWLETLY_EVAL_CPUSET:-any}" \
  --meta "llama_cpp=$build" --meta "host_cpu=$(grep -m1 'model name' /proc/cpuinfo | cut -d: -f2- | xargs)" \
  ${variant_meta[@]+"${variant_meta[@]}"} ${extra[@]+"${extra[@]}"}

# Peak resident memory of the server (weights that were read + KV cache + buffers) and the container's limits; on
# cgroup v2 also the container's peak, its anonymous (KV, state, buffers) and file-backed (mapped weights) parts and how
# often it hit its limit ("max": the kernel evicted weights to stay under it, so tokens re-read the disk).
hwm_kb=$(awk '/^VmHWM/ {print $2}' "/proc/$pid/status" 2>/dev/null || echo 0)
cg=$(ls -d /sys/fs/cgroup/system.slice/docker-"$(docker inspect -f '{{.Id}}' "$cid")".scope 2>/dev/null || true)
cg_peak=$( [[ -n $cg ]] && cat "$cg/memory.peak" 2>/dev/null || echo 0)
cg_anon=$( [[ -n $cg ]] && awk '$1=="anon" {print $2}' "$cg/memory.stat" 2>/dev/null || echo 0)
cg_file=$( [[ -n $cg ]] && awk '$1=="file" {print $2}' "$cg/memory.stat" 2>/dev/null || echo 0)
cg_max=$( [[ -n $cg ]] && awk '$1=="max" {print $2}' "$cg/memory.events" 2>/dev/null || echo 0)
cg_oom=$( [[ -n $cg ]] && awk '$1=="oom_kill" {print $2}' "$cg/memory.events" 2>/dev/null || echo 0)
"$py" - "$json" "$hwm_kb" "$limits" "${cg_peak:-0}" "${cg_anon:-0}" "${cg_file:-0}" "${cg_max:-0}" "${cg_oom:-0}" <<'PY'
import json, sys
path, hwm_kb, limits = sys.argv[1], int(sys.argv[2] or 0), sys.argv[3].split()
peak, anon, file_, hit_max, oom = (int(x or 0) for x in sys.argv[4:9])
mb = lambda b: round(b / 1048576) if b else None
card = json.load(open(path, encoding="utf-8"))
card.setdefault("meta", {}).update(
    {
        "server_peak_rss_mb": round(hwm_kb / 1024) if hwm_kb else None,
        "container_peak_mb": mb(peak),
        "container_anon_mb_at_end": mb(anon),
        "container_file_mb_at_end": mb(file_),
        "container_hit_memory_limit": hit_max,
        "container_oom_kills": oom,
        "container_cpus": int(limits[0]) / 1e9 if limits and limits[0] != "0" else None,
        "container_memory_mb": int(limits[1]) // 1048576 if len(limits) > 1 and limits[1] != "0" else None,
    }
)
json.dump(card, open(path, "w", encoding="utf-8"), ensure_ascii=False, indent=2)
m = card["meta"]
print(f"peak RSS {m['server_peak_rss_mb']} MB, container peak {m['container_peak_mb']} MB of {m['container_memory_mb']} MB "
      f"(anon {m['container_anon_mb_at_end']}, file {m['container_file_mb_at_end']}; limit hit {hit_max}x); {path}")
PY
if [[ -n ${OWLETLY_EVAL_SCORECARDS:-} ]]; then
  # REVIEW.md is written either way (the folder stays valid); a run that fails the reply gates is marked not for review
  review_out="$("$py" -m owletly_brain.scorecards new-review "$json")"
  echo "$review_out"
  if [[ $review_out == *"not for review"* ]]; then
    echo "stop: this run can never be accepted, the model stays off; no review (kb/runbooks/ai-models.md §4.6 step 3)" >&2
  else
    echo "next: the Bangla review of $out_dir/REVIEW.md, then commit the folder (kb/runbooks/ai-models.md §4.6)"
  fi
fi
