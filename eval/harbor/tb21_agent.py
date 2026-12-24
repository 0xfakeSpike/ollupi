"""Stop the timed-out agent in this trial before Harbor starts verification."""
import asyncio

from ollupi_agent import Ollupi as Original

CLEANUP = r"""
set -u
# procfs is scoped to this task container. Match the exact executable inode.
for p in /proc/[0-9]*; do
    [ "$p/exe" -ef /installed-agent/ollupi-eval ] || continue
    pid=${p##*/}
    kill -TERM "$pid" 2>/dev/null || true
    for step in 1 2 3 4 5 6 7 8 9 10; do
        [ "$p/exe" -ef /installed-agent/ollupi-eval ] || break
        sleep 0.1
    done
    if [ "$p/exe" -ef /installed-agent/ollupi-eval ]; then
        kill -KILL "$pid" 2>/dev/null || true
    fi
    echo "signalled task agent PID $pid"
done
"""


class Ollupi(Original):
    async def run(self, instruction, environment, context):
        try:
            return await super().run(instruction, environment, context)
        except asyncio.CancelledError:
            try:
                result = await asyncio.wait_for(
                    environment.exec(command=CLEANUP, user='root'), timeout=12)
                self.logger.info("Agent cancellation cleanup rc=%s %s",
                                 result.return_code, (result.stdout or "").strip())
            except Exception as exc:
                self.logger.warning("Agent cancellation cleanup failed: %s", type(exc).__name__)
            raise
