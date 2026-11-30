"""Real browser-only boundary assertions; never authenticates a real user."""
import json
import re
import sys
from urllib.parse import urlsplit

from playwright.sync_api import sync_playwright

phase = "startup"


def run(c):
    global phase
    checks = []

    def require(ok, name):
        if not ok:
            raise RuntimeError(name)
        checks.append("browser_" + name)

    phase = "driver"
    with sync_playwright() as p:
        # Exact ephemeral test key only. No blanket TLS bypass, proxy, existing
        # profile, extensions, injected security headers or patched API replies.
        phase = "launch"
        browser = p.chromium.launch(executable_path=c["chrome"], headless=True, args=[
            "--disable-gpu", "--no-proxy-server",
            "--host-resolver-rules=MAP vf-studio.test 127.0.0.1,MAP sub.vf-studio.test 127.0.0.1,MAP vf-provider.test 127.0.0.1",
            "--ignore-certificate-errors-spki-list=" + c["spki"],
        ])
        try:
            phase = "context"
            context = browser.new_context(service_workers="block")
            context.set_default_timeout(6000)
            page = context.new_page()
            callback_addresses_clean = []

            def observe_request(request):
                if request.method == "POST" and urlsplit(request.url).path == "/identity/business-browser/callback":
                    callback_addresses_clean.append(not urlsplit(request.frame.url).fragment
                                                    and not urlsplit(request.url).fragment)

            page.on("request", observe_request)
            origin, provider = c["origin"], c["provider"]
            allowed = {origin, provider, c["subdomain"], c["http_origin"]}
            blocked = []

            def network_guard(route):
                parts = urlsplit(route.request.url)
                authority = parts.scheme + "://" + parts.netloc
                if authority in allowed:
                    route.continue_()
                else:
                    blocked.append(True)
                    route.abort()

            context.route("**/*", network_guard)

            def visit_json(url):
                response = page.goto(url)
                return response.json()

            phase = "navigation"
            visit_json(origin + "/bootstrap")
            cookies = context.cookies()
            names = {item["name"] for item in cookies}
            require(len(cookies) == 5 and set(c["flow_names"]).issubset(names), "cookie_classes_delivered")
            require(all(item["secure"] and item["httpOnly"] and item["sameSite"] == "Lax"
                        and item["path"] == "/" and item["domain"] == "vf-studio.test"
                        for item in cookies), "secure_httponly_lax_host_only")
            require(page.evaluate("document.cookie") == "", "httponly_not_script_visible")
            local = page.evaluate("fetch('/echo').then(r=>r.json())")
            require(set(local["names"]) == names and local["site"] == "same-origin", "same_origin_cookie_delivery")
            require(not visit_json(c["subdomain"] + "/echo")["names"], "subdomain_cookie_isolation")
            require(not visit_json(provider + "/echo")["names"], "provider_cookie_isolation")
            require(not visit_json(c["http_origin"] + "/echo")["names"], "http_withholds_secure_cookie")

            # Drive top-level navigation from a truly different site, not goto
            # from an opaque new page. This permits Lax cookies for safe GET.
            page.goto(provider + "/")
            page.evaluate("url=>{const a=document.createElement('a');a.href=url;a.textContent='return';document.body.append(a)}", origin + "/echo")
            with page.expect_navigation():
                page.get_by_text("return", exact=True).click()
            top = json.loads(page.inner_text("body"))
            require(set(top["names"]) == names and top["site"] == "cross-site", "cross_site_top_get_keeps_lax")

            page.goto(provider + "/")
            page.evaluate("url=>{const f=document.createElement('form');f.method='POST';f.action=url;document.body.append(f);f.submit()}", origin + "/echo")
            page.wait_for_url(origin + "/echo")
            post = json.loads(page.inner_text("body"))
            require(not post["names"] and post["site"] == "cross-site" and post["method"] == "POST", "cross_site_post_withholds_lax")

            page.goto(provider + "/")
            page.evaluate("url=>{const f=document.createElement('iframe');f.src=url;document.body.append(f)}", origin + "/echo")
            page.wait_for_function("document.querySelector('iframe').contentWindow !== null")
            frame = next(f for f in page.frames if f != page.main_frame)
            frame.wait_for_url(origin + "/echo")
            embedded = json.loads(frame.inner_text("body"))
            require(not embedded["names"] and embedded["site"] == "cross-site", "cross_site_frame_withholds_lax")

            page.goto(origin + "/")
            bootstrap = page.evaluate("fetch('/identity/business-browser/csrf',{headers:{'X-VF-Browser-Request':'csrf'}}).then(r=>r.status)")
            require(bootstrap == 200, "automatic_fetch_metadata_csrf_accepted")
            require(page.goto(origin + "/identity/business-browser/csrf").status == 403, "navigation_csrf_rejected")
            page.goto(origin + "/")
            status = page.evaluate("c=>fetch('/mutation',{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-ID':c.csrf_id,'X-CSRF-Token':c.proof},body:'{}'}).then(r=>r.status)", c)
            require(status == 200, "automatic_origin_cookie_csrf_mutation")
            status = page.evaluate("fetch('/mutation',{method:'POST',headers:{'Content-Type':'application/json'},body:'{}'}).then(r=>r.status)")
            require(status == 403, "missing_csrf_proof_rejected")
            visit_json(origin + "/clear-flow")
            remaining = {item["name"] for item in context.cookies()}
            require(remaining == names - {c["flow_names"][0]}, "clear_one_flow_preserves_other_cookies")

            isolated = browser.new_context(service_workers="block")
            try:
                isolated.route("**/*", network_guard)
                other = isolated.new_page()
                require(not other.goto(origin + "/echo").json()["names"], "independent_context_cookie_isolation")
            finally:
                isolated.close()

            # The embedded production receiver script and CSP run unchanged.
            callback = origin + "/identity/business-browser/callback"
            page.goto(callback + "#state=invalid&handoff_ref=fixture-invalid")
            page.get_by_role("alert").wait_for()
            require(page.evaluate("location.hash") == "" and page.inner_text("#title") == "本次登录无法继续", "invalid_fragment_cleared_without_callback")
            require(visit_json(origin + "/stats")["callbacks"] == 0, "invalid_fragment_zero_post")

            for ref, title in (("fixture-unavailable", "暂时无法完成登录"), ("fixture-undelivered", "登录结果尚未确认")):
                page.goto(provider + "/")
                response = page.goto(callback + "#state=" + c["proof"] + "&handoff_ref=" + ref)
                page.get_by_role("alert").wait_for()
                require(page.evaluate("location.hash") == "" and page.inner_text("#title") == title
                        and "nonce-" in response.header_value("content-security-policy"), ref.replace("fixture-", "fragment_") + "_conservative_state")

            page.goto(provider + "/")
            page.goto(callback + "#state=" + c["proof"] + "&handoff_ref=fixture-pending")
            page.wait_for_url(origin + "/#/settings?browser_intent=*")
            stats = visit_json(origin + "/stats")
            require(stats["callbacks"] == 3 and stats["fragment_safe"] is True
                    and page.evaluate("localStorage.length+sessionStorage.length") == 0,
                    "receiver_nonce_post_no_fragment_referer_storage_leak")
            require(len(callback_addresses_clean) == 3 and all(callback_addresses_clean), "fragment_removed_before_callback_post")
            require(not blocked, "only_isolated_page_origins_contacted")
            return {"schema": "vf.browser-boundary-checks/v1", "browser": browser.version, "checks": checks}
        finally:
            browser.close()


if __name__ == "__main__":
    try:
        result = run(json.load(sys.stdin))
    except RuntimeError as error:
        code = str(error)
        if not code.replace("_", "").isalnum() or len(code) > 100:
            code = "isolated_browser_boundary_failed"
        print(json.dumps({"error": code}), file=sys.stderr)
        raise SystemExit(1)
    except Exception as error:
        # No traceback: browser exceptions can embed request URLs or headers.
        reason = re.sub(r"https?://\S+", "fixture-url", str(error).splitlines()[0])[:150]
        reason = re.sub(r"/[^\s]+", "fixture-path", reason)
        print(json.dumps({"error": "isolated_browser_boundary_failed", "phase": phase,
                          "reason": reason}), file=sys.stderr)
        raise SystemExit(1)
    print(json.dumps(result, sort_keys=True))
