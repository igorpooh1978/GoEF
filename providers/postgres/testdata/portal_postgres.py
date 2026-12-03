import argparse
import os
from pathlib import Path
import secrets
import subprocess
import sys
import time


IMAGE = "postgres:16.15-alpine"
USER = "goef_portal_test"


def run_fixture(pattern, count, race, ef_dll):
    workdir = Path(__file__).resolve().parents[1]
    password = secrets.token_hex(24)
    marker = secrets.token_hex(16)
    docker_env = {**os.environ, "POSTGRES_PASSWORD": password}
    container = subprocess.check_output(
        [
            "docker", "run", "--rm", "--detach", "-p", "127.0.0.1::5432",
            "-e", "POSTGRES_USER=" + USER, "-e", "POSTGRES_PASSWORD",
            IMAGE, "-c", "goef.portal_fixture=" + marker,
        ],
        env=docker_env, text=True, timeout=180,
    ).strip()
    try:
        deadline = time.monotonic() + 90
        while True:
            try:
                ready = subprocess.run(
                    ["docker", "exec", container, "pg_isready", "-h", "127.0.0.1", "-U", USER],
                    stdout=subprocess.DEVNULL, check=False, timeout=15,
                )
                if ready.returncode == 0:
                    break
            except subprocess.TimeoutExpired:
                pass
            if time.monotonic() >= deadline:
                raise RuntimeError("PostgreSQL 16.15 did not become ready")
            time.sleep(0.25)

        host, port = subprocess.check_output(
            ["docker", "port", container, "5432/tcp"], text=True, timeout=25,
        ).strip().rsplit(":", 1)
        if host != "127.0.0.1" or not port.isdecimal():
            raise RuntimeError("unexpected PostgreSQL fixture endpoint")
        go_env = {key: value for key, value in os.environ.items() if not key.startswith("PG")}
        go_env.update({
            "GOWORK": "off", "GOTOOLCHAIN": "go1.27.4", "PGHOST": host, "PGPORT": port,
            "PGUSER": USER, "PGPASSWORD": password, "PGDATABASE": USER, "PGSSLMODE": "disable",
            "GOEF_PORTAL_PG_FIXTURE": marker,
        })
        if ef_dll is not None:
            go_env["GOEF_BILLING_EF_DLL"] = str(ef_dll)
        version = subprocess.check_output(["go", "version"], cwd=workdir, env=go_env, text=True, timeout=30)
        if not version.startswith("go version go1.27.4 "):
            raise RuntimeError("the fixture requires Go 1.27.4")
        print(version.strip(), flush=True)
        flags = ["-race"] if race else []
        return subprocess.run(
            ["go", "test", "-mod=readonly", *flags, "-v", "-run", pattern, "-count", str(count), "."],
            cwd=workdir, env=go_env, check=False, timeout=150,
        ).returncode
    finally:
        subprocess.run(["docker", "stop", container], stdout=subprocess.DEVNULL, check=True, timeout=30)


def main():
    parser = argparse.ArgumentParser(description="Run the portal fixture on disposable PostgreSQL 16.15 Alpine.")
    parser.add_argument("--run", default="^TestPortalPostgres")
    parser.add_argument("--count", type=int, default=1)
    parser.add_argument("--race", action="store_true")
    parser.add_argument("--ef-dll", type=Path, help="prebuilt EF billing comparison DLL")
    options = parser.parse_args()
    if options.count < 1:
        parser.error("--count must be positive")
    try:
        ef_dll = options.ef_dll.resolve(strict=True) if options.ef_dll is not None else None
        if ef_dll is not None and (not ef_dll.is_file() or ef_dll.suffix.lower() != ".dll"):
            parser.error("--ef-dll must name a built .NET DLL")
        return run_fixture(options.run, options.count, options.race, ef_dll)
    except (OSError, RuntimeError, subprocess.SubprocessError) as error:
        print(f"Portal PostgreSQL fixture failed ({type(error).__name__}).", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
