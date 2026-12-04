# ollupi serve under launchd

Runs `ollupi serve` on a Mac as a launchd agent of the logged-in user: it starts at login and again whenever it stops. The desktop app connects to it as to any other server, by its address and a token.

```bash
go install -tags sqlite_fts5 github.com/0xfakeSpike/ollupi/cmd/ollupi@v0.35.14
mkdir -p ~/Library/Logs/ollupi
cp com.ollupi.serve.plist ~/Library/LaunchAgents/
chmod 600 ~/Library/LaunchAgents/com.ollupi.serve.plist
```

Edit the copy with your macOS user name and two different secrets generated with `openssl rand -hex 32`. Save the Cloudflare bridge connection from Desktop settings, then keep or copy its `data/deployment.sqlite` into the configured `--home`. This database also contains the shared model catalog and its API keys. To use a standalone Mac runner instead, supply `OLLUPI_MAC_SANDBOX_URL` and `OLLUPI_MAC_SANDBOX_TOKEN`. Add `--starter-skills /path/to/skills` to start new profiles with skills from that folder.

```bash
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.ollupi.serve.plist
launchctl kickstart -k gui/$(id -u)/com.ollupi.serve   # restart after editing
tail -f ~/Library/Logs/ollupi/serve.log
```

In the desktop app, add a server at `ws://127.0.0.1:7777` with the token `<operator-token>.<profile>`. Use `admin` for a new home.

To stop it for good:

```bash
launchctl bootout gui/$(id -u)/com.ollupi.serve
```
