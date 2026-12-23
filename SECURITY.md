# Security

Please report problems privately with **Report a vulnerability** on the
Security tab of this repository, not in a public issue.

## What to expect of claude-net

- Looking at a project, however hostile, never runs its code and never writes to it.
- Text from logs and file names can't control your terminal.
- `connect` changes only settings files inside the project folder.
- It makes no network connections.
- Messages are kept in folders that only your user can write to.

## What it can't protect against

Any program running as your user can put a message in the mailbox, and Claude
will take it as yours. That includes an agent with shell access that has been
tricked by something it read. If that worries you, connect only projects where
you need messages; `claude-net disconnect` turns them off.

Keep the program outside of your projects, as the installer does. The hook runs
it after every tool call, so an agent should not be able to replace it.
