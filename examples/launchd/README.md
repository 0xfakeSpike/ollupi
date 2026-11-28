# ollupi serve under launchd

Runs `ollupi serve` on a Mac as a launchd agent of the logged-in user: it starts at login and again whenever it stops. The desktop app connects to it as to any other server, by its address and a token.

```bash
go install -tags sqlite_fts5 github.com/0xfakeSpike/ollupi/cmd/ollupi@latest
mkdir -p ~/Library/Logs/ollupi
cp com.ollupi.serve.plist ~/Library/LaunchAgents/
chmod 600 ~/Library/LaunchAgents/com.ollupi.serve.plist
```

Edit the copy: replace `YOU` with your user name and the two tokens with secrets of your own (`openssl rand -hex 32` makes one). Drop `--scratch scratch` for a new home; keep it for a home the desktop app's own backend used before, so the first profile's folders stay where they are. Add `--starter-skills /path/to/skills` to start new profiles with the skills in that folder, as [`../skills`](../skills).

```bash
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.ollupi.serve.plist
launchctl kickstart -k gui/$(id -u)/com.ollupi.serve   # restart after editing
tail -f ~/Library/Logs/ollupi/serve.log
```

In the desktop app, add a server at `ws://127.0.0.1:7777` with the token `<operator-token>.<profile>`: `admin` for a new home, `default` for one the app's own backend used before.

To stop it for good:

```bash
launchctl bootout gui/$(id -u)/com.ollupi.serve
```
