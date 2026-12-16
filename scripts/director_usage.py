"""Filter Studio service logs for one member. Reads only retained logs.

The operator supplies a member UUID from Studio, or the same 16-hex subject
reference used in project diagnostics. No account data goes to kubectl.
"""
import argparse
import hashlib
import datetime
import http.cookiejar
import os
import urllib.request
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
        event = re.search(r'(?:^| )(?:msg=)?(studio\.skill\.call|studio\.project\.(?:create|list)\.unattributed) ', body)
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
    elif message not in ("studio.project.create.unattributed","studio.project.list.unattributed"):
        return None
    if not all(re.fullmatch(pattern, str(fields.get(key, ""))) for key, pattern in allowed.items()):
        return None
    if "stage" in fields:
        allowed.update(stage=r"listed|list_failed|groups_not_requested|invalid_locations|invalid_request|no_destination|choose_destination|destination_denied|created|create_failed|create_unknown|readback_failed|ready",
                       group_count=r"-1|[0-9]{1,9}", include_groups=r"true|false", has_group_id=r"true|false",
                       personal_allowed=r"true|false", **{key:r"0|[1-5][0-9]{2}" for key in ("list_status","create_status","open_status")})
        for key in ("include_groups","has_group_id","personal_allowed"):
            if type(fields.get(key)) is bool:
                fields[key] = str(fields[key]).lower()
    try:
        ts = datetime.datetime.fromisoformat(stamp.replace("Z", "+00:00"))
        if ts.tzinfo is None:
            return None
    except ValueError:
        return None
    return {"utc": ts.astimezone(datetime.timezone.utc).isoformat(), "event": message, **{key: fields[key] for key in allowed}}


def member_ref(username):
    """Resolve one local username via the existing 5090 Studio admin API."""
    origin = "https://studio.dev.verdantflare.ai"

    class NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, *args, **kwargs):
            return None

    client = urllib.request.build_opener(NoRedirect(), urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))

    def request(path, payload=None):
        req = urllib.request.Request(origin + path, data=json.dumps(payload).encode() if payload is not None else None,
                                     headers={"Origin": origin, "Content-Type": "application/json"})
        with client.open(req, timeout=30) as response:
            return json.loads(response.read() or b"{}")

    request("/api/login", {"username": os.environ["STUDIO_TEST_USERNAME"],
                           "password": os.environ["STUDIO_TEST_PASSWORD"]})
    try:
        after = ""
        while True:
            page = request("/studio/local-members/v1" + ("?after=" + after if after else ""))
            for item in page["items"]:
                if item["username"] == username:
                    return subject_ref(item["user_id"])
            if not page.get("next") or page["next"] == after:
                raise SystemExit("No matching local member")
            after = str(uuid.UUID(page["next"]))
    finally:
        request("/api/logout", {})


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--context", required=True)
    parser.add_argument("--since", default="24h", type=lambda v: v if re.fullmatch(r"[1-9][0-9]{0,2}[hm]", v) else parser.error("expected e.g. 2h"))
    parser.add_argument("--by-name", action="store_true", help="read a 5090 local username from stdin, requires Studio test admin environment")
    args = parser.parse_args()
    if args.by_name and args.context != "dev.verdantflare.ai":
        parser.error("username lookup is limited to the 5090 dev context")
    value = input().strip()
    subject = member_ref(value) if args.by_name else subject_ref(value)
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
