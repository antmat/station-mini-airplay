"""Pair with Apple TV on the Mini. Never copy pairing records to the host."""
import argparse
import getpass
import hashlib
from ipaddress import IPv4Address
from pathlib import Path
import re
import subprocess


def address(value):
    ip = IPv4Address(value)
    if not ip.is_private or ip.is_loopback or ip.is_unspecified or ip.is_link_local:
        raise argparse.ArgumentTypeError("Укажите IPv4 в домашней сети")
    return str(ip)


def main():
    parser = argparse.ArgumentParser(description="Сопряжение Мини и Apple TV")
    parser.add_argument("station", type=address)
    parser.add_argument("tv", type=address)
    parser.add_argument("--port", type=int, default=2222, help="порт SSH на Мини")
    args = parser.parse_args()
    ssh = ["ssh", "-T", "-p", str(args.port), "-o", "StrictHostKeyChecking=yes",
           "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "root@" + args.station]
    data = "/data/alice-homebrew/state/plugin-data/mini-airplay-out"
    binary = (Path(__file__).resolve().parent / "dist/plugin.elf").read_bytes()
    expected = hashlib.sha256(binary).hexdigest()
    remote = subprocess.check_output(ssh + ["umask 077; mktemp -d /tmp/mini-pair.XXXXXX"],
                                     text=True).strip()
    if not re.fullmatch(r"/tmp/mini-pair\.[0-9A-Za-z]{6}", remote):
        raise SystemExit("Некорректный временный путь")
    try:
        actual = subprocess.check_output(ssh + [
            f"umask 077; cat > {remote}/plugin && chmod 700 {remote}/plugin && "
            f"sha256sum {remote}/plugin"], input=binary).decode().split()[0]
        if expected != actual:
            raise SystemExit("Хеш программы на Мини не совпал")
        cmd = (f"umask 077; test ! -L {data} && mkdir -p {data} && "
               f"{remote}/plugin pair --protocol airplay2 --pair-file {data}/pair-{args.tv} {args.tv}")
        with subprocess.Popen(ssh + [cmd], stdin=subprocess.PIPE, stderr=subprocess.PIPE,
                              stdout=subprocess.DEVNULL, text=True) as proc:
            try:
                for line in proc.stderr:
                    if "Enter the PIN" in line:
                        code = getpass.getpass("Код на экране Apple TV: ")
                        if not re.fullmatch("[0-9]{4}", code):
                            raise SystemExit("Нужны четыре цифры")
                        proc.stdin.write(code + "\n")
                        proc.stdin.flush()
                        proc.stdin.close()
                if proc.wait() != 0:
                    raise SystemExit("Не удалось выполнить сопряжение. Проверьте адрес и код.")
                print("Готово. Укажите адрес Apple TV в настройках плагина.")
            finally:
                if proc.poll() is None:
                    proc.terminate()
    finally:
        subprocess.run(ssh + [f"rm -f {remote}/plugin && rmdir {remote}"], check=True)


if __name__ == "__main__":
    main()
