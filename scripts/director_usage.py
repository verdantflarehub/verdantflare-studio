"""Filter Studio service logs for one member. Reads only retained logs.

The operator supplies a member UUID from Studio, or the same 16-hex subject
reference used in project diagnostics. No account data goes to kubectl.
"""
import argparse
import hashlib
import json
import re
import subprocess
import sys
import uuid


def subject_ref(value):
    if re.fullmatch(r"[0-9a-f]{16}", value):
        return value
    return hashlib.sha256(str(uuid.UUID(value)).encode()).hexdigest()[:16]


def select(line, subject):
    stamp, _, body = line.partition(" ")
    if not re.fullmatch(r"[0-9T:.Z+-]+", stamp):
        return None
    # Accept Go's default logger or the structured slog handlers. Never echo
    # arbitrary log text or unrecognized fields in an operator report.
    if body.startswith("{"):
        try:
            fields = json.loads(body)
        except ValueError:
            return None
        if not isinstance(fields, dict):
            return None
        message = fields.get("msg")
    else:
        event = re.search(r'(?:^| )(?:msg=)?(studio\.skill\.call|studio\.project\.create\.unattributed) ', body)
        if not event:
            return None
        message = event[1]
        fields = dict(re.findall(r'\b([a-z_0-9]+)=([a-zA-Z0-9._-]+)', body[event.end():]))
    if fields.get("subject_ref") != subject:
        return None
    allowed = {"request_id": r"[0-9a-f-]{36}", "tool": r"[a-z.0-9_]{1,64}",
               "status": r"[1-5][0-9]{2}", "workspace_ref": r"[a-f0-9]{16}"}
    if message == "studio.skill.call" and fields.get("skill") == "verdantflare-director-local":
        allowed.update(version=r"[0-9]{1,6}(?:\.[0-9]{1,6}){2}", manifest_sha256=r"[0-9a-f]{64}",
                       source=r"meta|argument", run_id=r"[0-9a-f]{32}")
    elif message != "studio.project.create.unattributed":
        return None
    if not all(re.fullmatch(pattern, str(fields.get(key, ""))) for key, pattern in allowed.items()):
        return None
    return {"utc": stamp, "event": message, **{key: fields[key] for key in allowed}}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--context", required=True)
    parser.add_argument("--since", default="24h", type=lambda v: v if re.fullmatch(r"[1-9][0-9]{0,2}[hm]", v) else parser.error("expected e.g. 2h"))
    args = parser.parse_args()
    subject = subject_ref(input().strip())
    proc = subprocess.Popen(["kubectl", "--context", args.context, "-n", "verdantflare-station",
                             "logs", "-l", "app.kubernetes.io/name=verdantflare-studio", "-c", "studio",
                             "--tail=-1", "--timestamps", "--since="+args.since],
                            text=True, stdout=subprocess.PIPE)
    count = 0
    for line in proc.stdout:
        event = select(line, subject)
        if event:
            print(json.dumps(event))
            count += 1
    if proc.wait():
        raise SystemExit("Studio log query incomplete")
    print(f"{count} matching events in retained logs", file=sys.stderr)


if __name__ == "__main__":
    main()
