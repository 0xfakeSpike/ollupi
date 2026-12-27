"""Build the standalone Ollupi evaluation pair, independent of the server image."""
import argparse
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import re
import struct
import subprocess
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parent.parent
RUNNER_REVISION = "a0caabd1e1f56038f81897c713276549031d7f94"


def static_elf(path, arch):
    # Inspect program headers without executing a possibly foreign binary.
    with path.open("rb") as f:
        header = f.read(64)
        if (len(header) != 64 or header[:6] != b"\x7fELF\x02\x01"
                or struct.unpack_from("<H", header, 18)[0] != {"amd64": 62, "arm64": 183}[arch]):
            raise ValueError(f"{path} is not Linux/{arch} ELF64")
        offset = struct.unpack_from("<Q", header, 32)[0]
        size, count = struct.unpack_from("<HH", header, 54)
        if not count or size < 56:
            raise ValueError(f"{path} has invalid program headers")
        for index in range(count):
            f.seek(offset + index * size)
            if struct.unpack("<I", f.read(4))[0] in (2, 3):  # PT_DYNAMIC, PT_INTERP
                raise ValueError(f"{path} requires dynamic linking")


def sha256(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def package(stage, output, version, arch):
    output.mkdir(parents=True, exist_ok=True)
    archive = output / f"ollupi-eval-{version}-linux-{arch}.tar.gz"
    with archive.open("wb") as raw, gzip.GzipFile(filename="", fileobj=raw, mode="wb", mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode="w|") as tar:
            for path in sorted(stage.iterdir()):
                entry = tarfile.TarInfo(path.name)
                entry.size = path.stat().st_size
                entry.mode = 0o755 if path.name.startswith("ollupi-") else 0o644
                with path.open("rb") as f:
                    tar.addfile(entry, f)
    digest = sha256(archive)
    archive.with_name(archive.name + ".sha256").write_text(f"{digest}  {archive.name}\n")
    print(archive, digest)


def build(runner, output, version, arch):
    if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9.+-]{0,95}", version):
        raise ValueError("Expected a version or commit identifier")
    env = dict(os.environ, GOOS="linux", GOARCH=arch, GOWORK="off")
    with tempfile.TemporaryDirectory() as tmp:
        stage = Path(tmp) / "package"
        stage.mkdir()
        # Build the exact runner used by both TB workflows, never local changes.
        source = Path(tmp) / "runner"
        files = subprocess.check_output(["git", "archive", RUNNER_REVISION], cwd=runner)
        with tarfile.open(fileobj=io.BytesIO(files)) as tar:
            tar.extractall(source, filter="data")
        common = ["go", "build", "-trimpath", "-buildvcs=false", "-mod=readonly"]
        engine = stage / "ollupi-eval"
        sandbox = stage / "ollupi-sandbox-linux"
        subprocess.run([*common, "-tags", "harbor", "-ldflags", "-s -w", "-o", sandbox, "."],
                       cwd=source, env=dict(env, CGO_ENABLED="0"), check=True)
        flags = f"-s -w -linkmode external -extldflags -static -X main.version={version}"
        subprocess.run([*common, "-tags", "sqlite_fts5", "-ldflags", flags, "-o", engine, "./eval"],
                       cwd=ROOT, env=dict(env, CGO_ENABLED="1", CC=env.get("CC", "musl-gcc")), check=True)
        for path in (engine, sandbox):
            static_elf(path, arch)
        revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
        dirty = subprocess.check_output(["git", "status", "--porcelain", "--untracked-files=no"], cwd=ROOT)
        manifest = dict(version=version, engine_revision=revision + ("-dirty" if dirty else ""),
                        runner_revision=RUNNER_REVISION, profile="container", arch=arch,
                        engine_sha256=sha256(engine), runner_sha256=sha256(sandbox))
        (stage / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")
        (stage / "LICENSE").write_bytes((ROOT / "LICENSE").read_bytes())
        (stage / "README.md").write_bytes((ROOT / "eval/standalone.md").read_bytes())
        package(stage, output, version, arch)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runner", type=Path, required=True, help="ollupi-sandbox-linux git checkout")
    parser.add_argument("--out", type=Path, default=ROOT / "eval/build/dist")
    parser.add_argument("--version", required=True)
    parser.add_argument("--arch", choices=("amd64", "arm64"), default="amd64")
    args = parser.parse_args()
    build(args.runner, args.out, args.version, args.arch)
