"""Harbor agent that runs ollupi's eval command inside each task's container; see eval/README.md."""

import json
import os
from pathlib import Path
from typing import Literal, override

from harbor.agents.capabilities import AgentCapabilities
from harbor.agents.installed.base import BaseInstalledAgent, with_prompt_template
from harbor.agents.options import InstalledAgentOptions
from harbor.models.trajectories.trajectory import Trajectory
from harbor.environments.base import BaseEnvironment
from harbor.models.agent.context import AgentContext

from runner_build import checked_pair, incompatibility, requirements

BUILD_DIR = Path(__file__).resolve().parent.parent / "build"
BINARY = "/installed-agent/ollupi-eval"
RUNNER = "/installed-agent/ollupi-sandbox-linux"
ARCHES = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}


class OllupiOptions(InstalledAgentOptions):
    reasoning_effort: Literal["default", "none", "minimal", "low", "medium", "high", "xhigh", "max"] | None = None


class Ollupi(BaseInstalledAgent):
    options_model = OllupiOptions
    # Harbor 0.24 accepts the option but has no capability flag for it.
    capabilities = AgentCapabilities(skills=True, atif=True, **(
        {"reasoning_effort": True} if "reasoning_effort" in AgentCapabilities.model_fields else {}
    ))

    @staticmethod
    @override
    def name() -> str:
        return "ollupi"

    @override
    def get_version_command(self) -> str | None:
        return f"{BINARY} -version"

    @override
    async def install(self, environment: BaseEnvironment) -> None:
        machine = (await environment.exec(command="uname -m")).stdout.strip()
        # A static native agent can run inside an emulated task image on Linux.
        arch = os.environ.get("OLLUPI_EVAL_ARCH") or ARCHES.get(machine)
        if arch not in ("amd64", "arm64"):
            raise ValueError(f"ollupi: unsupported eval architecture {arch or machine}")
        self.profile = os.environ.get("OLLUPI_EVAL_PROFILE", "strict")
        pair = checked_pair(BUILD_DIR, arch, self.profile)
        self._version = pair["agent_version"]
        required = requirements(environment.environment_dir.parent)
        mode = environment.network_policy.network_mode.value
        reason = incompatibility(self.profile, environment.type().value, required, mode)
        manifest = self.logs_dir / "sandbox.json"

        def record(status):
            manifest.write_text(json.dumps(dict(pair, requires=required, network_mode=mode, status=status), indent=2) + "\n")

        if reason:
            record("incompatible")
            raise RuntimeError("ollupi sandbox incompatible: " + reason)
        record("setup-failed")
        for name, destination in (("ollupi-eval-linux", BINARY), ("ollupi-sandbox-linux", RUNNER)):
            binary = BUILD_DIR / f"{name}-{arch}"
            if not binary.is_file():
                raise RuntimeError(f"ollupi: {binary} is missing; run eval/build.sh for a {machine} container")
            await environment.upload_file(binary, destination)
        await self.exec_as_root(environment, command=f"chmod 755 {BINARY} {RUNNER}")
        record("preflight")
        await self.exec_as_agent(environment, command=f"{BINARY} -check-sandbox",
                                 env={"OLLUPI_EVAL_PROFILE": self.profile}, timeout_sec=35)
        record("ready")

    @override
    def convert_trajectory(self, logs_dir: Path) -> Trajectory | None:
        path = logs_dir / "trajectory.json"
        if path.is_file():
            return Trajectory.model_validate_json(path.read_bytes())
        return None

    @override
    def populate_context_post_run(self, context: AgentContext) -> None:
        trace = self.convert_trajectory(self.logs_dir)
        if trace is None:
            return
        pending = [trace]
        totals = []
        while pending:
            item = pending.pop()
            pending.extend(item.subagent_trajectories or [])
            if item.final_metrics:
                totals.append(item.final_metrics)
        context.n_input_tokens = sum(t.total_prompt_tokens or 0 for t in totals)
        context.n_cache_tokens = sum(t.total_cached_tokens or 0 for t in totals)
        context.n_output_tokens = sum(t.total_completion_tokens or 0 for t in totals)

    @override
    @with_prompt_template
    async def run(self, instruction: str, environment: BaseEnvironment, context: AgentContext) -> None:
        if not self.model_name:
            raise ValueError("ollupi: pass the model with -m")
        forward = ("OLLUPI_API_KEY", "OLLUPI_API", "OLLUPI_BASE_URL", "OLLUPI_CONTEXT", "OLLUPI_OUTPUT",
                   "OLLUPI_REQUEST_METRICS", "OLLUPI_REASONING_EFFORT")
        env = {name: os.environ[name] for name in forward if name in os.environ}
        if self.options.reasoning_effort is not None:
            env["OLLUPI_REASONING_EFFORT"] = self.options.reasoning_effort
        if self.skills_dir:
            env["OLLUPI_EVAL_SKILLS_DIR"] = self.skills_dir
        if proxy := os.environ.get("OLLUPI_EVAL_PROXY"):
            local = "127.0.0.1,localhost,host.docker.internal,host.lima.internal"
            env.update(http_proxy=proxy, https_proxy=proxy, HTTP_PROXY=proxy, HTTPS_PROXY=proxy,
                       NO_PROXY=local, no_proxy=local)
        env |= {"OLLUPI_EVAL_PROFILE": self.profile, "OLLUPI_INSTRUCTION": instruction,
                "OLLUPI_MODEL": self.model_name.split("/", 1)[-1]}
        await self.exec_as_agent(
            environment,
            # Preserve the agent's exit status even under a plain POSIX shell.
            command=f"{BINARY} -out /logs/agent/ollupi-items.json "
                    "-atif-trajectory /logs/agent/trajectory.json > /logs/agent/ollupi.txt 2>&1",
            env=env,
        )
