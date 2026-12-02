#!/usr/bin/env python3
"""Audit the shipped model/runtime asset URLs without downloading model bodies.

Uses Python's standard library plus the system curl executable (>=8.4, no
installation needed). Catalog/config are read, never imported or changed. All supported runtime platforms are extracted, not only the host OS.
Redirect queries (including signed CDN URLs) are never written to reports.
"""
from __future__ import annotations

import argparse
import concurrent.futures
import datetime as dt
import hashlib
import json
from pathlib import Path
import re
import socket
import ssl
import subprocess
import time
import tempfile
import urllib.error
import urllib.parse

ROOT = Path(__file__).resolve().parents[1]
UA = "LocalMeetAssist-release-link-audit/1.0"
MAX_BODY_BYTES = 65536  # Also permits small redirect bodies before the 1-byte Range response.
SOURCES = ["internal/config/config.go", "internal/modelmanager/manager.go", "config.example.toml"]


def clean_url(value: str) -> str:
    """Keep unsigned source URLs only; strip credentials, query and fragment."""
    parsed = urllib.parse.urlsplit(value)
    host = parsed.hostname or ""
    if parsed.port:
        host += ":" + str(parsed.port)
    return urllib.parse.urlunsplit((parsed.scheme, host, parsed.path, "", ""))


def host(value: str) -> str:
    return urllib.parse.urlsplit(value).hostname or ""


def line_of(text: str, offset: int) -> int:
    return text.count("\n", 0, offset) + 1


def collect_manifest(root: Path = ROOT) -> tuple[list[dict], list[dict]]:
    texts = {name: (root / name).read_text(encoding="utf-8") for name in SOURCES}
    cfg = texts[SOURCES[0]]
    manager = texts[SOURCES[1]]
    example = texts[SOURCES[2]]
    entries: dict[str, dict] = {}

    def add(url: str, ident: str, kind: str, ref: str, platform: str = "all", note: str = "") -> None:
        assert url.startswith("https://") and clean_url(url) == url, "unexpected signed/catalog URL"
        record = entries.setdefault(url, {"source_url": url, "ids": [], "kind": kind,
                                          "platforms": [], "source_references": [], "notes": []})
        for key, value in [("ids", ident), ("platforms", platform), ("source_references", ref), ("notes", note)]:
            if value and value not in record[key]:
                record[key].append(value)

    config_urls = {}
    for match in re.finditer(r'(\w+URL):\s*"(https://[^"\s]+)"', cfg):
        key, url = match.groups()
        config_urls[key] = (url, f"{SOURCES[0]}:{line_of(cfg, match.start())}")
    assert len(config_urls) >= 11, "default model URL extraction unexpectedly incomplete"
    linked_config = set()
    current_card = ""
    for number, line in enumerate(manager.splitlines(), 1):
        card = re.search(r'\{ID:\s*"([^"]+)"', line)
        if card:
            current_card = card.group(1)
        setting = re.search(r'URL:\s*cfg\.Models\.(\w+)', line)
        if setting:
            key = setting.group(1)
            if key not in config_urls:
                raise ValueError(f"catalog references unknown Models.{key}")
            url, cfg_ref = config_urls[key]
            component = re.search(r'\{Name:\s*"([^"]+)"', line)
            ident = current_card + (":" + component.group(1) if component else "")
            add(url, ident, "model", cfg_ref)
            add(url, ident, "model", f"{SOURCES[1]}:{number}")
            linked_config.add(key)
        literal = re.search(r'URL:\s*"(https://[^"\s]+)"', line)
        if literal:
            add(literal.group(1), current_card, "model", f"{SOURCES[1]}:{number}")
    for key, (url, cfg_ref) in config_urls.items():
        if key not in linked_config:
            add(url, "config:" + key, "legacy_model_default", cfg_ref,
                note="Shipped configurable default; not a current model-manager card.")
    for number, line in enumerate(example.splitlines(), 1):
        for url in re.findall(r'"(https://[^"\s]+)"', line):
            if url not in entries:
                raise ValueError(f"example configuration has an unhandled URL: {clean_url(url)}")
            ref = f"{SOURCES[2]}:{number}"
            entries[url]["source_references"].append(ref)

    # These are the only runtime URL factories; fail loudly if a future factory
    # needs support instead of silently auditing only the current host platform.
    factories = [
        ("llamaRuntimeSpec", "llama-runtime"),
        ("llamaVulkanRuntimeSpec", "llama-vulkan-runtime"),
        ("whisperRuntimeSpec", "whisper-runtime"),
    ]
    for function, ident in factories:
        start = manager.index("func " + function + "(")
        end = manager.find("\nfunc ", start + 1)
        body = manager[start:end if end >= 0 else len(manager)]
        tag = re.search(r'const tag = "([^"]+)"', body).group(1)
        prefix = re.search(r'spec\.URL\s*=\s*"(https://[^\"]+)"\s*\+\s*tag\s*\+\s*"/"\s*\+\s*a\.name', body).group(1)
        assets = list(re.finditer(r'"(darwin|linux|windows)/(amd64|arm64)":\s*\{"([^"]+)"', body))
        assert assets, f"no platform assets extracted from {function}"
        for asset in assets:
            system, arch, filename = asset.groups()
            url = prefix + tag + "/" + filename
            add(url, ident, "runtime", f"{SOURCES[1]}:{line_of(manager, start + asset.start())}",
                platform=f"{system}/{arch}")
    start = manager.index("func onnxRuntimeSpec(")
    end = manager.index("\nfunc ", start + 1)
    onnx = manager[start:end]
    version = re.search(r'version = "([^"]+)"', onnx).group(1)
    default_version = re.search(r'RuntimeVersion:\s*"([^"]+)"', cfg).group(1)
    assert version == default_version, "ONNX catalog and default runtime version differ"
    template = re.search(r'spec\.URL\s*=\s*"(https://[^\"]+)"\s*\+\s*version\s*\+\s*"([^\"]+)"\s*\+\s*version\s*\+\s*"([^\"]+)"', onnx)
    assert template, "ONNX URL template changed; update this extractor"
    url = template.group(1) + version + template.group(2) + version + template.group(3)
    onnx_assets = list(re.finditer(r'"(darwin|linux|windows)/(amd64|arm64)":\s*"([^"]+)"', onnx))
    assert len(onnx_assets) == 6, "ONNX platform extraction unexpectedly incomplete"
    for asset in onnx_assets:
        system, arch, entry = asset.groups()
        add(url, "onnx-runtime", "runtime", f"{SOURCES[1]}:{line_of(manager, start + asset.start())}",
            platform=f"{system}/{arch}", note="NuGet entry: " + entry)
    # Detect unhandled additional literal download hosts/factories.
    dynamic = re.findall(r'spec\.URL\s*=\s*"(https://[^\"]+)"', manager)
    assert len(dynamic) == 4, "runtime URL factories changed; update this extractor"
    metadata = [{"path": name, "sha256": hashlib.sha256(text.encode()).hexdigest()} for name, text in texts.items()]
    return sorted(entries.values(), key=lambda entry: (entry["kind"], entry["source_url"])), metadata


def classify_error(reason: BaseException) -> str:
    value = reason.reason if isinstance(reason, urllib.error.URLError) else reason
    if isinstance(value, ssl.SSLError):
        return "tls_error"
    if isinstance(value, socket.gaierror):
        return "dns_error"
    if isinstance(value, (TimeoutError, socket.timeout)):
        return "network_timeout"
    if isinstance(value, PermissionError):
        return "local_policy_error"
    text = str(value).lower()
    if "sandbox" in text or "operation not permitted" in text or "permission denied" in text:
        return "local_policy_error"
    return "network_error"


def safe_error(reason: BaseException) -> str:
    # Exception strings may include a URL. Never write arbitrary exception text.
    value = reason.reason if isinstance(reason, urllib.error.URLError) else reason
    category = classify_error(reason)
    if isinstance(value, OSError):
        return f"{category}: {type(value).__name__}; errno={value.errno}"
    return f"{category}: {type(value).__name__}"


def probe_once(url: str, method: str, timeout: int, direct: bool = False) -> dict:
    started = time.monotonic()
    result = {"method": method, "range": "bytes=0-0" if method == "GET" else None,
              "redirect_chain": [], "http_status": None, "resolved_location_host": None,
              "content_length": None, "content_range": None, "total_size_bytes": None, "body_bytes_read": 0}
    try:
        # The system curl uses the OS certificate store. Python installations
        # with absent CA files should not be 'fixed' by disabling TLS checks.
        with tempfile.TemporaryDirectory(prefix="lma-link-audit-") as temporary:
            body = Path(temporary) / "body"
            command = ["/usr/bin/curl", "--silent", "--show-error", "--location", "--max-redirs", "10",
                       "--proto", "=https", "--proto-redir", "=https", "--connect-timeout", str(timeout),
                       "--max-time", str(timeout), "--user-agent", UA, "--header", "Accept-Encoding: identity",
                       "--dump-header", "-", "--output", str(body),
                       "--write-out", "\nLMA_AUDIT_META\t%{http_code}\t%{url_effective}\t%{size_download}\n"]
            if direct:
                command += ["--noproxy", "*"]
            if method == "HEAD":
                command += ["--head"]
            else:
                # curl >=8.4 enforces this even if Range is ignored or the
                # response has no Content-Length. Never download a large model.
                command += ["--range", "0-0", "--max-filesize", str(MAX_BODY_BYTES)]
            command.append(url)
            completed = subprocess.run(command, capture_output=True, text=True, timeout=timeout + 5)
            # Raw redirect headers and effective signed URL exist only in this
            # process's memory, never a temp/report/log file or tool output.
            raw_headers, marker, metadata = completed.stdout.rpartition("LMA_AUDIT_META\t")
            if marker:
                code, resolved, downloaded = metadata.strip().split("\t", 2)
                result["http_status"] = int(code) or None
                result["resolved_location_host"] = host(resolved) or None
            current = url
            final_headers = {}
            for block in re.split(r"\r?\n\r?\n", raw_headers.strip()):
                lines = block.splitlines()
                if not lines or not lines[0].startswith("HTTP/"):
                    continue
                fields = lines[0].split()
                block_code = int(fields[1]) if len(fields) > 1 and fields[1].isdigit() else 0
                headers = {}
                for line in lines[1:]:
                    if ":" in line:
                        key, value = line.split(":", 1)
                        headers[key.lower().strip()] = value.strip()
                if "location" in headers:
                    location = urllib.parse.urljoin(current, headers["location"])
                    result["redirect_chain"].append({"http_status": block_code, "from_host": host(current), "to_host": host(location)})
                    current = location
                final_headers = headers
            length = final_headers.get("content-length")
            if length and length.isdigit():
                result["content_length"] = int(length)
            content_range = final_headers.get("content-range")
            if content_range and re.fullmatch(r"bytes [0-9]+-[0-9]+/[0-9]+|bytes \*/[0-9]+", content_range):
                result["content_range"] = content_range
                result["total_size_bytes"] = int(content_range.rsplit("/", 1)[1])
            elif method == "HEAD" or result["http_status"] == 200:
                result["total_size_bytes"] = result["content_length"]
            result["content_type"] = final_headers.get("content-type")
            result["body_bytes_read"] = body.stat().st_size if method == "GET" and body.exists() else 0
            result["curl_exit_code"] = completed.returncode
            limited = method == "GET" and completed.returncode in {56, 63} and result["http_status"] == 200 and "maximum file size exceeded" in completed.stderr.lower()
            if limited:
                result["body_limit_reached"] = True
            elif completed.returncode:
                category = {5: "dns_error", 6: "dns_error", 28: "network_timeout",
                            35: "tls_error", 51: "tls_error", 58: "tls_error", 60: "tls_error",
                            77: "tls_configuration_error", 90: "tls_error"}.get(completed.returncode, "network_error")
                if "operation not permitted" in completed.stderr.lower() or "permission denied" in completed.stderr.lower():
                    category = "local_policy_error"
                result["error_category"] = category
                result["error"] = f"{category}: curl exit {completed.returncode}"
            assert result["body_bytes_read"] <= MAX_BODY_BYTES, "curl did not enforce the GET body size limit"
    except subprocess.TimeoutExpired:
        result["error_category"] = "network_timeout"
        result["error"] = "network_timeout: curl process timeout"
    except OSError as error:
        result["error_category"] = classify_error(error)
        result["error"] = safe_error(error)
    result["elapsed_seconds"] = round(time.monotonic() - started, 3)
    return result


def probe(entry: dict, timeout: int, retries: int, direct: bool = False) -> dict:
    result = dict(entry)
    result["checked_at_utc"] = dt.datetime.now(dt.timezone.utc).isoformat()
    attempts = []
    for method in ("HEAD", "GET"):
        for attempt in range(retries):
            response = probe_once(entry["source_url"], method, timeout, direct=direct)
            response["attempt"] = attempt + 1
            attempts.append(response)
            status = response["http_status"]
            retry = response.get("error_category") in {"network_timeout", "network_error", "dns_error"} or status in {429, 500, 502, 503, 504}
            if not retry or attempt + 1 == retries:
                break
            time.sleep(min(2, 0.5 * (2 ** attempt)))
    get = next(item for item in reversed(attempts) if item["method"] == "GET")
    head = next(item for item in reversed(attempts) if item["method"] == "HEAD")
    status = get["http_status"]
    if status in {200, 206} and not get.get("error"):
        verdict = "available"
    elif status in {404, 410}:
        verdict = "broken_http"
    elif status in {401, 403, 451}:
        verdict = "restricted_http"
    elif status == 429:
        verdict = "rate_limited"
    elif status and status >= 500:
        verdict = "upstream_http_error"
    elif get.get("error") and status:
        verdict = get["error_category"]
    elif status:
        verdict = "unexpected_http_status"
    elif head["http_status"] in {200, 206}:
        verdict = "head_available_get_inconclusive"
    else:
        verdict = get.get("error_category", "network_error")
    result.update({"verdict": verdict, "http_status": status,
                   "resolved_location_host": get["resolved_location_host"],
                   "total_size_bytes": get["total_size_bytes"] or (head["total_size_bytes"] if head["http_status"] == 200 else None),
                   "attempts": attempts})
    return result


def markdown(report: dict) -> str:
    lines = ["# Model/runtime download link audit — " + report["audit_date"], "",
             "## Result", "", f"- Unique asset URLs checked: **{len(report['results'])}**.",
             f"- Verdict counts: `{json.dumps(report['verdict_counts'], sort_keys=True)}`.",
             "- Every URL is a complete shipped asset path, not a repository/home page.",
             "- Supported runtime bindings: macOS, Linux, Windows × amd64/arm64; Vulkan is absent on macOS by design.",
             "- ONNX uses one shared NuGet archive with six exact platform entries; macOS Whisper uses one universal archive.",
             "- No mirror URLs are shipped in the inspected catalog. User-supplied overrides and local model files are out of scope.",
             "- Includes the legacy configurable unquantized Whisper small URL even though it has no current card.", "",
             "## Method and limitations", "",
             "Each URL received HEAD and GET `Range: bytes=0-0`, following redirects. GET bodies are capped at 64 KiB even if Range is ignored (normally one byte is received). "
             "Transient DNS/network/429/5xx failures receive bounded retries. TLS verification stays enabled. "
             "Only final/redirect **hosts** are retained, never signed URLs or query strings. "
             "This proves HTTP availability only, not the checksum or the complete archive contents.", "",
             "A local DNS/TLS/network/policy failure is **inconclusive**, not proof of an upstream broken URL. "
             "HTTP 404/410 is reported separately from HTTP 401/403/451 and transient 5xx.", "",
             "## Reproduce", "", "```sh", f"python3 scripts/audit-model-downloads.py --date {report['audit_date']}" + (" --direct" if not report["method"]["environment_proxy_used"] else "") + " --stdout", "```", "",
             "Sources are hashed in the JSON report; the script re-extracts all platform maps from the working tree.", "",
             "## Complete URL matrix", "",
             "| IDs | Platforms | Verdict | GET HTTP | Final host | Total bytes | Source URL | Source locations |",
             "|---|---|---|---:|---|---:|---|---|"]
    for entry in report["results"]:
        refs = ", ".join(f"[{Path(ref.split(':')[0]).name}:{ref.split(':')[1]}](<../../{ref.split(':')[0]}#L{ref.split(':')[1]}>)" for ref in entry["source_references"])
        lines.append("| " + " | ".join([", ".join(entry["ids"]), ", ".join(entry["platforms"]), entry["verdict"],
            str(entry["http_status"] or "—"), entry["resolved_location_host"] or "—", str(entry["total_size_bytes"] or "—"),
            f"[{entry['source_url']}]({entry['source_url']})", refs]) + " |")
    lines += ["", "## Local network environment", "",
              "Transport: system curl with OS certificate trust; TLS and hostname verification are enabled. "
              + ("This audit used direct HTTPS for each request (`--noproxy '*'`), without changing environment or persistent proxy settings."
                 if not report["method"]["environment_proxy_used"] else "Environment proxy settings were honored."), ""]
    if report.get("environment_checks_using_default_proxy"):
        lines += ["Default-proxy control probes (HEAD only; these do not override the direct asset results):", ""]
        for control in report["environment_checks_using_default_proxy"]:
            lines.append(f"- `{host(control['source_url'])}`: HTTP `{control['http_status']}`, curl exit `{control.get('curl_exit_code')}`, `{control.get('error_category', 'ok')}`.")
    lines += ["", "## Relevant existing tests", "",
              "- [manager_test.go](<../../internal/modelmanager/manager_test.go>): download/hash/config behavior and ONNX NuGet source.",
              "- [archive_integration_test.go](<../../internal/modelmanager/archive_integration_test.go>), [archive_symlink_test.go](<../../internal/modelmanager/archive_symlink_test.go>), [archive_test.go](<../../internal/modelmanager/archive_test.go>): native runtime extraction.",
              "- [local_summary_test.go](<../../internal/modelmanager/local_summary_test.go>): llama runtime and Vulkan cards, diarization embedding cards.",
              "- [models_recommended_test.go](<../../internal/server/models_recommended_test.go>): exact recommended model set.",
              "- [models_local_test.go](<../../internal/server/models_local_test.go>): local model activation, preserves configured remote endpoint.",
              "- [models_resources_test.go](<../../internal/server/models_resources_test.go>): model resource requirements.", "",
              "The HTTP audit does not replace these local correctness tests.", ""]
    return "\n".join(lines)


def self_test() -> None:
    from unittest.mock import patch
    entries, _ = collect_manifest()
    assert len(entries) == len({entry["source_url"] for entry in entries})
    assert clean_url("https://user:secret@example.com/model?token=secret#fragment") == "https://example.com/model"
    assert sum(len(entry["platforms"]) for entry in entries if entry["kind"] == "runtime") == 22

    def fake_curl(command, **kwargs):
        assert "--insecure" not in command and "-k" not in command
        assert command[command.index("--max-filesize") + 1] == str(MAX_BODY_BYTES)
        Path(command[command.index("--output") + 1]).write_bytes(b"x")
        return subprocess.CompletedProcess(command, 0,
            "HTTP/2 302\r\nLocation: https://cdn.example.com/model?signature=secret\r\n\r\n"
            "HTTP/2 206\r\nContent-Length: 1\r\nContent-Range: bytes 0-0/1234\r\n\r\n"
            "LMA_AUDIT_META\t206\thttps://cdn.example.com/model?signature=secret\t1\n", "")
    with patch("subprocess.run", side_effect=fake_curl):
        response = probe_once("https://origin.example.com/model", "GET", 20, direct=True)
    assert response["http_status"] == 206 and response["total_size_bytes"] == 1234
    assert response["resolved_location_host"] == "cdn.example.com" and response["body_bytes_read"] == 1
    assert "secret" not in json.dumps(response) and "signature=" not in json.dumps(response)
    for status, expected in [(404, "broken_http"), (410, "broken_http"), (403, "restricted_http"), (503, "upstream_http_error")]:
        def fake_probe(url, method, timeout, direct=False):
            return {"method": method, "http_status": status, "resolved_location_host": "example.com", "total_size_bytes": None}
        with patch.dict(globals(), {"probe_once": fake_probe}):
            assert probe({"source_url": "https://example.com/model"}, 20, 1)["verdict"] == expected
    print(json.dumps({"self_test": "passed", "unique_urls": len(entries), "runtime_platform_bindings": 22}))


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--date", default=dt.date.today().isoformat())
    parser.add_argument("--timeout", type=int, default=20)
    parser.add_argument("--retries", type=int, default=3)
    parser.add_argument("--workers", type=int, default=5)
    parser.add_argument("--manifest-only", action="store_true")
    parser.add_argument("--self-test", action="store_true", help="Run offline extraction/redaction/classification tests")
    parser.add_argument("--stdout", action="store_true", help="Print sanitized audit JSON without writing/replacing reports")
    parser.add_argument("--direct", action="store_true", help="Ignore environment proxies for these requests only; keep TLS verification enabled")
    args = parser.parse_args()
    if args.self_test:
        self_test()
        return
    dt.date.fromisoformat(args.date)
    entries, sources = collect_manifest()
    if args.manifest_only:
        print(json.dumps({"sources": sources, "entries": entries}, ensure_ascii=False, indent=2))
        return
    if min(args.timeout, args.retries, args.workers) < 1:
        parser.error("timeout/retries/workers must be positive")
    curl_version = subprocess.run(["/usr/bin/curl", "--version"], capture_output=True, text=True, check=True).stdout.splitlines()[0]
    version = re.search(r"curl (\d+)\.(\d+)\.(\d+)", curl_version)
    if not version or tuple(map(int, version.groups())) < (8, 4, 0):
        raise SystemExit("curl >=8.4 is required to enforce body limits without Content-Length")
    started = dt.datetime.now(dt.timezone.utc).isoformat()
    with concurrent.futures.ThreadPoolExecutor(max_workers=args.workers) as pool:
        results = list(pool.map(lambda entry: probe(entry, args.timeout, args.retries, direct=args.direct), entries))
    counts = {}
    for result in results:
        counts[result["verdict"]] = counts.get(result["verdict"], 0) + 1
    environment_checks = []
    if args.direct:
        for origin in sorted({host(entry["source_url"]) for entry in entries}):
            url = next(entry["source_url"] for entry in entries if host(entry["source_url"]) == origin)
            environment_checks.append({"source_url": url, **probe_once(url, "HEAD", args.timeout, direct=False)})
    report = {"schema_version": 1, "audit_date": args.date, "started_at_utc": started,
              "finished_at_utc": dt.datetime.now(dt.timezone.utc).isoformat(), "sources": sources,
              "method": {"user_agent": UA, "methods": ["HEAD", "GET"], "range": "bytes=0-0",
                         "max_get_body_bytes": MAX_BODY_BYTES, "follow_redirects": True, "verify_tls": True,
                         "timeout_seconds": args.timeout, "max_attempts_per_method": args.retries,
                         "workers": args.workers, "signed_redirect_urls_recorded": False,
                         "http_backend": "/usr/bin/curl", "environment_proxy_used": not args.direct,
                         "curl_version": curl_version},
              "environment_checks_using_default_proxy": environment_checks,
              "verdict_counts": counts, "results": results}
    if args.stdout:
        print(json.dumps(report, ensure_ascii=False, indent=2))
        return
    directory = ROOT / "docs" / "release-audits"
    directory.mkdir(parents=True, exist_ok=True)
    prefix = directory / (args.date + "-model-downloads")
    # Avoid accidental overwrite of an audit already published/reviewed.
    for suffix in (".json", ".md"):
        if prefix.with_suffix(suffix).exists():
            raise SystemExit(f"Audit already exists: {prefix.with_suffix(suffix).relative_to(ROOT)}")
    prefix.with_suffix(".json").write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    prefix.with_suffix(".md").write_text(markdown(report), encoding="utf-8")
    print(json.dumps({"urls": len(results), "verdict_counts": counts,
                      "reports": [str(prefix.with_suffix(ext).relative_to(ROOT)) for ext in (".json", ".md")]}, ensure_ascii=False))


if __name__ == "__main__":
    main()
