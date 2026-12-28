# ollupi serve under launchd

Runs `ollupi serve` on a Mac as a launchd agent of the logged-in user: it starts at login and again whenever it stops. The desktop app connects to it as to any other server, by its address and a token.

```bash
go install -tags sqlite_fts5 github.com/ollupi/ollupi/cmd/ollupi@main
mkdir -p ~/Library/Logs/ollupi ~/Library/LaunchAgents
cp com.ollupi.serve.plist ~/Library/LaunchAgents/
chmod 600 ~/Library/LaunchAgents/com.ollupi.serve.plist
```

From the example directory, copy the plist as shown above. Match its binary path to `command -v ollupi` and its home to the directory verified in [the server guide](https://ollupi.app/operate/serve). Stop the foreground process before loading the agent. Edit the copy with your macOS user name and two different secrets generated with `openssl rand -hex 32`. Save the Cloudflare bridge connection from Desktop settings, then keep or copy its `data/deployment.sqlite` into the configured `--home`. This database also contains the shared model catalog and its API keys. To use a standalone Mac runner instead, supply `OLLUPI_MAC_SANDBOX_URL` and `OLLUPI_MAC_SANDBOX_TOKEN` under `EnvironmentVariables` or reuse the saved endpoint. For managed checkouts set `OLLUPI_MAC_SANDBOX_MODE=workspace` when supplying the URL. Supervise the runner separately. Add `--starter-skills /path/to/skills` to start new profiles with skills from that folder.

```bash
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.ollupi.serve.plist
curl -i http://127.0.0.1:7777/healthz
tail -f ~/Library/Logs/ollupi/serve.log
```

In the desktop app, add a server at `ws://127.0.0.1:7777` with the token `<operator-token>.<profile>`. Use `admin` for a new home.

To stop the job, or before bootstrapping an edited plist, unload it.

```bash
launchctl bootout gui/$(id -u)/com.ollupi.serve
```
