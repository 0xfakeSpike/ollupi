"""Identity and capability checks for the pair of binaries installed by Harbor."""

import hashlib
import json
import os
import subprocess
import sys
from pathlib import Path

CAPABILITIES = {"network", "system-write", "background-services"}


def digest(path):
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def revision(repo):
    def git(*args):
        return subprocess.check_output(["git", "-C", repo, *args], text=True).strip()
    return git("rev-parse", "HEAD") + ("-dirty" if git("status", "--porcelain") else "")


def record(root, runner, arch, profile, version):
    build = root / "eval/build"
    pair = dict(arch=arch, profile=profile, version=version,
                engine_revision=revision(root), runner_revision=revision(runner),
                engine_sha256=digest(build / f"ollupi-eval-linux-{arch}"),
                runner_sha256=digest(build / f"ollupi-sandbox-linux-{arch}"))
    pair["agent_version"] = (f"{version}+{profile}.{arch}."
                             f"{pair['engine_sha256'][:12]}.{pair['runner_sha256'][:12]}")
    (build / f"manifest-{arch}.json").write_text(json.dumps(pair, indent=2) + "\n")


def checked_pair(build, arch, profile):
    pair = json.loads((build / f"manifest-{arch}.json").read_text())
    if profile not in ("strict", "container") or pair["profile"] != profile or pair["arch"] != arch:
        raise RuntimeError("sandbox profile or architecture mismatch, rebuild eval with the requested profile")
    for component, name in (("engine", "ollupi-eval-linux"), ("runner", "ollupi-sandbox-linux")):
        if digest(build / f"{name}-{arch}") != pair[component + "_sha256"]:
            raise RuntimeError(f"{component} binary differs from build manifest, rebuild eval")
    return pair


def requirements(task_dir):
    # Only explicit declarations. Do not inspect instructions, solutions or tests.
    path = os.environ.get("OLLUPI_EVAL_REQUIREMENTS")
    if path:
        mapping = json.loads(Path(path).read_text())
        if not isinstance(mapping, dict):
            raise ValueError("expected a task to capability list mapping")
        required = mapping.get(task_dir.name)
    else:
        required = None
    if required is None:
        config = task_dir / "task.toml"
        if config.is_file():
            import tomllib
            required = tomllib.loads(config.read_text()).get("metadata", {}).get("ollupi_requires")
    if required is None:
        return None
    if not isinstance(required, list) or not all(isinstance(v, str) and v in CAPABILITIES for v in required):
        raise ValueError(f"invalid sandbox requirements for {task_dir.name}")
    return sorted(set(required))


def incompatibility(profile, backend, required, network_mode=None):
    if profile == "container":
        if backend != "docker":
            return "container mode requires a trusted disposable Docker environment"
    elif profile == "strict":
        if required:
            return "strict sandbox does not provide " + ", ".join(required)
    else:
        return "unknown sandbox profile"
    if required and "network" in required and network_mode == "no-network":
        return "task network disabled by Harbor"
    return None


if __name__ == "__main__":
    record(Path(sys.argv[1]), Path(sys.argv[2]), *sys.argv[3:])
