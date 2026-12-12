# Keep it running

herdr-push sends nothing while it does not run. Back to the [README](../README.md).

**macOS (launchd).** Save this as `~/Library/LaunchAgents/dev.herdr-push.plist`, then run `launchctl load ~/Library/LaunchAgents/dev.herdr-push.plist`:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>dev.herdr-push</string>
  <key>ProgramArguments</key><array><string>/opt/homebrew/bin/herdr-push</string></array>
  <key>EnvironmentVariables</key><dict>
    <key>PATH</key><string>/Users/YOU/.local/bin:/usr/bin:/bin</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardErrorPath</key><string>/Users/YOU/Library/Logs/herdr-push.log</string>
</dict></plist>
```

Use the path `command -v herdr-push` prints. `PATH` must include the folder where `hc` lives (the herdr app installer puts it in `~/.local/bin`). The log names agents and what was pressed, so it goes to your own `~/Library/Logs`, not to `/tmp`, which every user of the machine can read and write.

**Linux (systemd user unit).** Save this as `~/.config/systemd/user/herdr-push.service`, then run `systemctl --user enable --now herdr-push`:

```ini
[Unit]
Description=herdr-push

[Service]
ExecStart=/home/linuxbrew/.linuxbrew/bin/herdr-push
Environment=PATH=%h/.local/bin:/usr/bin:/bin
Restart=always

[Install]
WantedBy=default.target
```
