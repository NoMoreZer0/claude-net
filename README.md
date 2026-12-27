# claude-net

**See your Claude Code session as a living network, and talk to every agent in it.**

![A network growing as Claude launches agents](docs/network.gif)

Run it in a second terminal, next to Claude Code. Your project sits in the
middle. Each subagent Claude launches grows its own cluster around it, in the
shape of its type, and lines show which files it is working on.

- **Watch live**, or replay any past session at the speed you like
- **See all your sessions at once**, across all your projects
- **Open an agent** to see its task, every step it took and its report
- **Talk to it** while it works, without interrupting the others
- **Clear away** agents that are done, one at a time or all at once
- **Private**: it reads local files, has no telemetry and makes no network connections

## Setup

You need macOS or Linux and [Claude Code](https://code.claude.com).

**1. Install**

```sh
curl -fsSL https://raw.githubusercontent.com/NoMoreZer0/claude-net/main/install.sh | sh
```

This downloads the ready-made program to `~/.local/bin`. Run it again to update.

<details>
<summary><b>Other ways to install</b></summary>

- **By hand:** download the file for your system from
  [Releases](https://github.com/NoMoreZer0/claude-net/releases/latest), unpack
  it and put `claude-net` in a folder on your path.
- **With [Go](https://go.dev/dl/) 1.21 or newer:**
  `go install github.com/NoMoreZer0/claude-net@latest`
- **From source:**

  ```sh
  git clone https://github.com/NoMoreZer0/claude-net
  cd claude-net
  go build -o claude-net .
  ./claude-net
  ```
</details>

**2. Run it in your project folder**, with Claude Code open there in another terminal

```sh
cd your-project
claude-net
```

That's all you need for watching.

**3. To talk to agents**, connect the project once

```sh
claude-net connect
```

<details>
<summary><b>"command not found: claude-net"</b></summary>

Add its folder to your path, then open a new terminal:

```sh
echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc    # for bash: ~/.bashrc
```

If you installed it with `go install`, the folder is `$HOME/go/bin` instead.
</details>

<details>
<summary><b>Try it without a session of your own</b></summary>

This makes an invented session, the one in the pictures, and plays it. Run it
from a clone of this repository:

```sh
python3 docs/demo.py /tmp/net-demo
CLAUDE_CONFIG_DIR=/tmp/net-demo/claude claude-net replay skyport-demo
```
</details>

## Fly into an agent

Click an agent, or pick it with the arrow keys and press `enter`. The camera
flies in and its history opens beside it.

![Flying into one agent, then on to another](docs/zoom.gif)

## Several sessions at once

Run `claude-net` in a folder where several Claude Code sessions are open, and they
share one map: each has its own hub, named after what it is working on, with its
agents around it. New sessions join by themselves, and those you close leave. If
two of them change the same file, it gets the same yellow mark as with agents.

`claude-net all` shows every project that has an open session, side by side:

```
 ALL  3 projects   6 sessions   12 agents working   3 conflicts
 notes  3 sessions · 3 conflicts · 5 working │ shop  1 session · 3 working
```

Pick one with the arrow keys and press `enter`, or click it, to fly in. Inside,
everything works as it does with a single project. `esc` flies back out.

A session counts as open while Claude Code is running it. Once none of them is,
the next one you start gets a new map. A session that Claude Code doesn't list as
running counts for as long as it writes to its log, and 2 minutes longer. Older
versions have no such list; with them it is an hour.

## Talk to an agent

Press `m`, type, press `enter`. The agent reads your message after its current
step and answers in the same panel.

![Sending a message to a working agent and getting a reply](docs/chat.gif)

| The agent is | What happens |
|---|---|
| Working | It reads your message after its current step |
| Finished | Claude is asked to pass your message on |
| Claude itself, idle | It wakes up and answers |

Approvals still belong in the Claude Code window: Claude doesn't accept a
message from here as permission for something.

## Clear away old agents

Long sessions collect finished agents. Open one and click `× delete`, or press
`x`: the view flies out and its cluster falls apart. `× delete … unused agents`
under the list, or `X`, clears all that have finished or failed.

![Deleting one agent, then all unused ones](docs/delete.gif)

They stay away when you start `claude-net` again, but nothing is lost: this only
changes the picture, never Claude Code's own logs, and `claude-net replay` still
shows everyone. An agent that is given new work comes back by itself. One that is
still working can't be deleted; after 10 minutes of silence it counts as finished.

## Reading the picture

![The whole network with the agent list](docs/network.png)

| On screen | Meaning |
|---|---|
| Grey web in the middle | Your project: files, folders, and files that mention each other |
| White hub | The main Claude session. Further sessions have pale colours |
| Coloured hub | A subagent. Same type, similar colour; bigger means more tokens written |
| Shape of a cluster | The type of agent, see below |
| Dots in a cluster | Its steps, such as reading a file or running a command |
| Lines to the middle | The files it touched last |
| Bigger file dot | More than one agent touched that file |
| Yellow ring and `!` | Two agents or sessions changed this file while both were working |
| Moving cluster | Still working |
| Still, faded cluster | Finished |
| Red | Something failed |

The bottom line and both histories say who changed the file and when: "edited" if
it was with an edit tool, "probably edited" if it was read out of a shell command.
Changes made inside scripts, by names with wildcards or variables, and to whole
folders are not noticed. Deleting either agent clears the mark.

Each type of agent has its own shape, chosen by its name:

| Shape | Types such as |
|---|---|
| Radar | tester, reviewer, security-auditor |
| Circuit | developer, backend |
| Jellyfish | artist, frontend |
| Crystal | designer, Plan |
| Helix | writer, composer |
| Globe | Explore, research |

Other types get a shape that is still free. With more than six types, some share one.

What a working agent is doing shows in how it moves:

| You see | It is |
|---|---|
| Sparks running into a breathing hub | Thinking; the longer, the more sparks |
| A bolt out of the hub | Starting a step |
| A blinking dot with a small spinner | Waiting for that step to finish |
| Rings spreading from the hub | Writing text |
| A red crack and a glitch | Hit by a failed step |

Claude Code's logs say when an agent is between two steps, not what it thinks.

## Keys

| Key | Does |
|---|---|
| `↑` `↓` or click | Pick an agent |
| `enter` or click again | Open it |
| `m` | Write to it: `enter` sends, `shift+enter` starts a new line |
| `x` | Delete it from the network, once it has finished |
| `X` | Delete all unused agents |
| `u` `d` or mouse wheel | Scroll its history |
| `esc` | Back, and with `claude-net all` out to all projects |
| `l` | Show or hide the list |
| `space` | Pause |
| `+` `-` `r` | Replay: faster, slower, restart |
| `q` | Quit |

## Commands

| Command | Does |
|---|---|
| `claude-net` | Follow the open sessions in this folder |
| `claude-net all` | Show every project that has an open session |
| `claude-net list` | List recent sessions |
| `claude-net replay [session]` | Play a session back |
| `claude-net connect` / `disconnect` | Turn messages on or off for this folder |
| `claude-net help` | Everything else |

## Good to know

- **Terminal:** it needs truecolor and a font with braille characters. iTerm2,
  Ghostty, Kitty, WezTerm and Alacritty have both. From 150 columns wide, the
  network and the chat fit side by side.
- **`shift+enter` sends anyway?** Your terminal doesn't report that key. Use
  `option+enter` or `ctrl+j`.
- **Selecting text:** the program uses the mouse, so hold `option` in iTerm2, or
  `shift` in most other terminals.
- **What `connect` changes:** it adds hooks to `.claude/settings.local.json` in
  your project, which `disconnect` removes. They hold the path of the program,
  so connect again if you move it, and keep that file out of git.
- **Updates to Claude Code:** its log format is internal and can change. If the
  picture stops making sense, please open an issue.

## Security

- Reads session logs in `~/.claude/projects` and the files of your project, or
  with `claude-net all` of every project that has an open session.
- Reads which sessions are running from the `.json` files in `~/.claude/sessions`:
  their ids and process numbers, nothing else.
- Writes messages to `~/.claude-net/mail`, readable only by you and removed once read.
- Remembers which agents you deleted in `~/.claude-net/deleted`.
- Any program running as you, including an agent with shell access, can also send
  messages to connected sessions. Connect only the projects where you need it.

Found a problem? See [SECURITY.md](SECURITY.md).

---

[MIT license](LICENSE). Unofficial project, not affiliated with Anthropic.
