#!/usr/bin/env bash
# Release Owletly's own adapter (beta D5 M2; kb/runbooks/ai-models.md §8.3 step 5): merge the LoRA adapter into its
# base, convert to GGUF, quantise to Q4_K_M, pin the SHA-256, print the catalog line for deploy/ai/own-models.catalog,
# and (only with --publish) upload the file to the PRIVATE Hugging Face repository of the recipe. Run it on the
# training machine after training/train_lora.py, never on the production server.
#
#   training/release.sh training/out/owletly-own-1                      # merge, convert, quantise, pin
#   training/release.sh training/out/owletly-own-1 --publish            # and upload (HF_TOKEN: the org's write token)
#
# Needs: python with transformers + peft (the training stack), a llama.cpp checkout ($LLAMA_CPP, default ./llama.cpp)
# built with llama-quantize, and for --publish the huggingface_hub package. The write token lives only on the training machine
# (Bitwarden, accounts-and-secrets.md §4.16); the server reads with OWLETLY_HUGGINGFACE_TOKEN (read-only).
set -euo pipefail

usage() { echo "usage: $0 <training/out/<name>> [--publish]" >&2; exit 2; }
[[ $# -ge 1 ]] || usage
out=$1
publish=0
[[ ${2:-} == --publish ]] && publish=1
[[ -f $out/run.json && -d $out/adapter ]] || { echo "$out has no run.json and adapter/ (training/train_lora.py)" >&2; exit 2; }
here="$(cd "$(dirname "$0")" && pwd)"
llama=${LLAMA_CPP:-./llama.cpp}

name=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["recipe"])' "$out/run.json")
base=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["base"]["model"])' "$out/run.json")
rev=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["base"]["revision"] or "")' "$out/run.json")
repo=$(python3 -c 'import sys,tomllib; r=tomllib.load(open(sys.argv[1],"rb"))["release"]; print(r["hf_repo"] if r.get("private") is True else "")' "$here/recipe.toml")
[[ -n $rev ]] || { echo "run.json has no pinned base revision" >&2; exit 1; }
[[ -n $repo ]] || { echo "recipe.toml [release] is not a private repository: refusing (gate G19)" >&2; exit 1; }

merged="$out/merged"
python3 - "$base" "$rev" "$out/adapter" "$merged" <<'PY'
import sys
import torch
from peft import PeftModel
from transformers import AutoModelForCausalLM, AutoTokenizer
base, rev, adapter, merged = sys.argv[1:]
model = AutoModelForCausalLM.from_pretrained(base, revision=rev, torch_dtype=torch.bfloat16)
model = PeftModel.from_pretrained(model, adapter).merge_and_unload()
model.save_pretrained(merged, safe_serialization=True)
AutoTokenizer.from_pretrained(adapter).save_pretrained(merged)
PY

f16="$out/$name-f16.gguf"
file="$name-Q4_K_M.gguf"
python3 "$llama/convert_hf_to_gguf.py" "$merged" --outtype f16 --outfile "$f16"
"$llama/build/bin/llama-quantize" "$f16" "$out/$file" Q4_K_M
rm -f "$f16"
sha=$(sha256sum "$out/$file" | cut -d' ' -f1)
bytes=$(stat -c %s "$out/$file")
echo "$sha  $file" >"$out/$file.sha256"
echo "ok: $out/$file ($bytes bytes, sha256 $sha)"

if [[ $publish -eq 1 ]]; then
  [[ -n ${HF_TOKEN:-} ]] || { echo "HF_TOKEN (the private organisation's write token) is not set" >&2; exit 1; }
  commit=$(python3 - "$repo" "$out/$file" "$file" "$name: $sha" <<'PY'
import sys
from huggingface_hub import HfApi
repo, path, name, message = sys.argv[1:]
api = HfApi()
api.create_repo(repo, private=True, exist_ok=True)
if not api.repo_info(repo).private:  # the repository must be private before anything goes up (gate G19)
    sys.exit(f"{repo} is not private: refusing to upload")
print(api.upload_file(path_or_fileobj=path, path_in_repo=name, repo_id=repo, commit_message=message).oid)
PY
)
  echo "published: https://huggingface.co/$repo (commit $commit)"
  echo "add to deploy/ai/own-models.catalog (then fetch-model.sh, eval-model.sh and the comparison, ai-models.md §8.7):"
  echo "$name-q4km|$repo|$commit|$file|$bytes|$sha|Apache-2.0"
else
  echo "not published (add --publish on the training machine to upload to the private $repo)"
fi
