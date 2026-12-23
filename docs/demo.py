#!/usr/bin/env python3
"""Make an invented project and Claude Code session to try claude-net with.
The images in the README were recorded from it.

  demo.py OUT          write the whole session at once, for replay
  demo.py OUT live     write it as it would happen, for live mode

The project goes to OUT/skyport and the session to OUT/claude. Then run:
  CLAUDE_CONFIG_DIR=OUT/claude claude-net replay skyport-demo
"""
import json, os, random, re, subprocess, sys, time
from datetime import datetime, timedelta, timezone

out = os.path.abspath(sys.argv[1])
live = len(sys.argv) > 2
rng = random.Random(11)
proj, sid = f"{out}/skyport", "skyport-demo"
HOOK = os.environ.get("CLAUDE_NET", "claude-net")

# ---- the project ----
areas = {
    "src/api": "bookings drones routes weather auth payments webhooks alerts health limits".split(),
    "src/api/middleware": "session cors ratelimit logging errors".split(),
    "src/planner": "planner graph corridor battery wind nofly cost solver window".split(),
    "src/planner/rules": "altitude noise payload daylight airspace".split(),
    "src/fleet": "fleet drone telemetry heartbeat dispatch charging firmware".split(),
    "src/db": "client schema bookingsRepo dronesRepo routesRepo usersRepo cache".split(),
    "src/db/migrations": [f"{i:03}_{n}" for i, n in enumerate("init drones routes payments audit index".split(), 1)],
    "src/ui": "app router theme store".split(),
    "src/ui/map": "mapView layers markers trails tiles legend".split(),
    "src/ui/booking": "bookingForm timePicker priceBox summary receipt".split(),
    "src/ui/fleetboard": "board droneCard batteryBar statusPill filters".split(),
    "src/ui/shared": "button modal toast table spinner icons".split(),
    "src/jobs": "queue nightly reports cleanup retry".split(),
    "src/lib": "geo money dates units result logger config ids".split(),
    "docs": "overview api planner fleet deploy security".split(),
    "infra": "network database workers dns secrets".split(),
}
files, ext = [], {"docs": ".md", "infra": ".tf", "src/db/migrations": ".sql"}
for d, names in areas.items():
    e = ext.get(d, ".tsx" if d.startswith("src/ui/") else ".ts")
    files += [f"{d}/{n}{e}" for n in names]
    if e in (".ts", ".tsx") and "ui/shared" not in d:
        files += [f"tests/{d[4:]}/{n}.test{e}" for n in names[::2]]
files += ["package.json", "tsconfig.json", "README.md", "Dockerfile", "docker-compose.yml"]
code = [f for f in files if f.endswith((".ts", ".tsx"))]
for f in files:
    p = f"{proj}/{f}"
    os.makedirs(os.path.dirname(p), exist_ok=True)
    near = [c for c in code if c.split("/")[1] == f.split("/")[1]] if f.count("/") else code
    deps = rng.sample(near, min(len(near), 2)) + rng.sample(code, 1 if rng.random() < .35 else 0)
    if ".test." in f:
        deps = ["src/" + f[6:].replace(".test", "")]
    with open(p, "w") as h:
        h.write("".join(f'import {{ x{i} }} from "{os.path.basename(d)}"\n' for i, d in enumerate(deps) if d != f))

# ---- the agents: start, length (s), calls, type, task, where, report ----
A = [
 (3, 85, 34, "Explore", "Map the booking flow", "src/api src/db src/ui/booking", "The booking flow touches 14 files. Slots are checked in planner/window.ts but reserved in bookingsRepo.ts, with no transaction around the two, so two customers can win the same slot."),
 (4, 100, 46, "Explore", "Trace route planning", "src/planner", "Routes come from solver.ts. It rebuilds the whole corridor graph on every request, which takes most of the time."),
 (5, 70, 22, "Explore", "Find fleet telemetry gaps", "src/fleet src/jobs", "Heartbeats are dropped when the queue restarts. Nothing retries them."),
 (6, 80, 16, "security-auditor", "Audit auth and webhooks", "src/api src/api/middleware infra", "Webhook signatures are compared with ==. Everything else in auth looks sound."),
 (108, 60, 18, "Plan", "Plan the slot-locking fix", "src/api src/db docs", "Three steps: a unique index, a transaction in bookingsRepo.ts, then a clear message in the form."),
 (112, 74, 24, "Plan", "Plan incremental routing", "src/planner", "Keep the corridor graph between requests and update only the cells whose wind or no-fly status changed."),
 (190, 190, 62, "backend-dev", "Lock slots while booking", "src/api src/db src/db/migrations", "Done. Two bookings for one slot can no longer both succeed; the second gets a clear error."),
 (193, 215, 88, "backend-dev", "Cache the corridor graph", "src/planner src/planner/rules src/lib", "Done. Planning a route went from 840 ms to 95 ms in the benchmark."),
 (196, 170, 40, "frontend-dev", "Live map trails", "src/ui/map src/ui/shared", "Done. Trails fade over two minutes and stay smooth with 200 drones."),
 (200, 180, 50, "frontend-dev", "Booking form states", "src/ui/booking src/ui/shared", "Done. The form explains when a slot was just taken and offers the next three."),
 (204, 130, 28, "backend-dev", "Retry lost heartbeats", "src/fleet src/jobs", "Done. Heartbeats survive a queue restart."),
 (210, 45, 9, "docs-writer", "Update the API guide", "docs", None),
 (285, 120, 44, "test-runner", "Load-test bookings", "tests/api tests/planner", "2,000 parallel bookings, no double-booked slot."),
 (292, 130, 36, "test-runner", "Test the planner cache", "tests/planner tests/planner/rules src/planner", "All 212 tests pass."),
 (300, 95, 20, "docs-writer", "Write the deploy guide", "docs infra", "The deploy guide covers rollout, rollback and the new index."),
 (345, 90, 30, "code-reviewer", "Review the locking change", "src/api src/db", "One remark: release the lock when payment fails. It has been fixed."),
 (352, 95, 38, "code-reviewer", "Review the planner cache", "src/planner src/lib", "The cache is invalidated correctly. No changes needed."),
 (358, 80, 26, "security-auditor", "Re-check webhooks", "src/api src/api/middleware", "Signatures are now compared in constant time."),
]
CHILD = {12: 6, 13: 7}  # these agents are launched by another agent
SAY = ["Reading how this fits together first.", "That explains it. Next I'll check who calls this.",
       "The types agree, so the change can stay small.", "One test fails, as expected. Fixing the cause.",
       "This part is done. Checking the edges.", "Looks right. Running the tests once more."]
start = datetime.now(timezone.utc) - timedelta(seconds=0 if live else 470)
sdir = f"{out}/claude/projects/" + re.sub(r"[^A-Za-z0-9]", "-", proj)
todo, n = [], 0
aid = lambda i: "" if i is None else f"a{i:02}f3c9{i:02}"

def put(t, who, typ, content, **msg):
    global n
    n += 1
    todo.append((t, n, who, {"type": typ, "cwd": proj, "message": {"id": f"m{n}", "content": content, **msg}}))

def call(t, dur, who, tool, inp, result="ok\n" * 3, err=False):
    c = f"c{n}"
    put(t, who, "assistant", [{"type": "tool_use", "id": c, "name": tool, "input": inp}], usage={"output_tokens": rng.randint(150, 1600)})
    put(t + dur, who, "user", [{"type": "tool_result", "tool_use_id": c, "content": result, "is_error": err}])
    return c

put(0, None, "user", "Customers sometimes book the same drone slot twice, and planning a route is slow. Find out why, fix both, and get it ready to ship.")
put(1, None, "assistant", [{"type": "text", "text": "I'll send agents to map the code first, then plan, build and check the two fixes."}])
for t in (95, 104, 182, 187, 280, 340, 440, 450):
    call(t, 1, None, "Read", {"file_path": f"{proj}/{rng.choice(code)}"})
metas = {}
for i, (t0, dur, calls, typ, task, where, report) in enumerate(A):
    c = call(t0, .3, None if i not in CHILD else CHILD[i], "Agent", {"description": task}, "started")
    metas[i] = {"agentType": typ, "description": task, "toolUseId": c}
    mine = [f for f in files if any(os.path.dirname(f) == w for w in where.split())]
    if len(mine) < 5: mine += [f for f in files if f.startswith("docs")]
    reads = "Read Read Read Grep Bash" if typ in ("Explore", "Plan", "security-auditor", "code-reviewer") else "Read Edit Edit Bash Write Grep"
    if typ == "test-runner": reads = "Bash Bash Read Edit"
    put(t0 + 1, i, "user", task + ". Report what you find in a few sentences.")
    at = [t0 + 2 + (dur - 4) * (k + rng.random() * .8) / calls for k in range(calls)]
    for k, t in enumerate(at):
        f = rng.choice(mine)
        tool = rng.choice(reads.split())
        if tool == "Bash": f = rng.choice([m for m in mine if m.endswith((".ts", ".tsx"))] or code)
        base = os.path.basename(f)
        inp = {"file_path": f"{proj}/{f}"}
        if tool == "Bash":
            inp = {"command": f"npm test -- {f}", "description": rng.choice(["Run tests for ", "Check types in ", "Time "]) + base}
        if tool == "Grep":
            inp = {"pattern": rng.choice(["reserveSlot", "corridorGraph", "heartbeat(", "verifySignature", "useTrail", "slotTaken"]), "path": f"{proj}/{f}"}
        if k % 9 == 2:
            put(t - .1, i, "assistant", [{"type": "text", "text": SAY[(k // 9 + i) % len(SAY)]}])
        bad = tool == "Bash" and rng.random() < .07
        call(t, .25, i, tool, inp, "Expected 1 booking, got 2\nexit code 1" if bad else "line\n" * rng.choice([4, 12, 30, 80, 200]), bad)
    if report:
        put(t0 + dur, i, "assistant", [{"type": "text", "text": report}], stop_reason="end_turn", usage={"output_tokens": 900})
    else:
        todo.append((t0 + dur, 10**6 + i, None, {"type": "queue-operation", "operation": "enqueue", "content":
            f"<task-notification><task-id>{aid(i)}</task-id><status>failed</status></task-notification>"}))
put(462, None, "assistant", [{"type": "text", "text": "Both problems are fixed, tested and reviewed. It's ready to ship."}], stop_reason="end_turn")
todo.sort(key=lambda x: x[:2])

# ---- writing it down ----
os.makedirs(f"{sdir}/{sid}/subagents", exist_ok=True)
seen = set()
def write(who, rec, when):
    p = f"{sdir}/{sid}.jsonl" if who is None else f"{sdir}/{sid}/subagents/agent-{aid(who)}.jsonl"
    if p not in seen:
        seen.add(p)
        open(p, "w").close()
        if who is not None:
            json.dump(metas[who], open(p[:-6] + ".meta.json", "w"))
    with open(p, "a") as h:
        h.write(json.dumps({**rec, "timestamp": when.isoformat().replace("+00:00", "Z")}) + "\n")

SKIP, PACE = float(os.environ.get("SKIP", 300)), float(os.environ.get("PACE", 2.5))
REPLY = os.environ.get("REPLY", "Will do. I'll keep the cache under 50 MB, drop the oldest cells first, and add a test for it.")
t_real, replies, told = time.time(), [], set()
for t, _, who, rec in todo:
    if not live:
        write(who, rec, start + timedelta(seconds=t))
        continue
    if t > SKIP:  # from here on, as it happens
        wait = t_real + (t - SKIP) / PACE - time.time()
        if wait > 0: time.sleep(wait)
    if who in told and '"text"' in json.dumps(rec):
        continue  # its answer comes next, not the script
    write(who, rec, datetime.now(timezone.utc) - timedelta(seconds=max(0, SKIP - t)))
    if t <= SKIP or rec["type"] != "user": continue
    r = subprocess.run([HOOK, "hook"], capture_output=True, text=True, input=json.dumps(
        {"session_id": sid, "agent_id": aid(who), "hook_event_name": "PostToolUse", "tool_name": "Read"})).stdout
    if r:
        now = datetime.now(timezone.utc)
        write(who, {"type": "attachment", "attachment": {"type": "hook_additional_context",
              "content": [json.loads(r)["hookSpecificOutput"]["additionalContext"]]}}, now)
        replies.append((time.time() + 1.6, who))
        told.add(who)
    for when, w in replies[:]:
        if time.time() > when:
            replies.remove((when, w))
            write(w, {"type": "assistant", "message": {"id": f"r{when}", "content": [{"type": "text", "text": REPLY}]}}, datetime.now(timezone.utc))
