import hashlib
import math
import os
from pathlib import Path
import re
import select
import shutil
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time
import wave

EXPECTED_SHA = '01737ab162691ea8541eccd5c2519d6b9542d0c865ea45a621c572796107d4bf'


def udp():
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.bind(('127.0.0.1', 0))
    return sock


class Receiver:
    def __init__(self):
        self.listener = socket.socket()
        self.listener.bind(('127.0.0.1', 0))
        self.listener.listen(1)
        self.listener.settimeout(15)
        self.audio, self.control, self.timing = udp(), udp(), udp()
        self.requests = []
        self.errors = []
        self.packets = []
        self.sdp = b''
        self.volume = None
        self.thread = threading.Thread(target=self.serve, daemon=True)
        self.thread.start()

    def serve(self):
        try:
            with self.listener.accept()[0] as conn:
                conn.settimeout(15)
                stream = conn.makefile('rb')
                while True:
                    line = stream.readline()
                    if not line:
                        break
                    method = line.decode().split()[0]
                    headers = {}
                    while True:
                        line = stream.readline()
                        if line == b'\r\n':
                            break
                        if not line:
                            raise RuntimeError('EOF inside RTSP headers')
                        name, value = line.decode().split(':', 1)
                        headers[name.lower()] = value.strip()
                    body = stream.read(int(headers.get('content-length', 0)))
                    self.requests.append(method)
                    extra = ['Session: local-test']
                    response = b''
                    if method == 'OPTIONS':
                        extra.append('Public: OPTIONS, ANNOUNCE, SETUP, RECORD, SET_PARAMETER, GET_PARAMETER, FLUSH, TEARDOWN')
                    elif method == 'ANNOUNCE':
                        self.sdp = body
                    elif method == 'SETUP':
                        extra.append('Transport: RTP/AVP/UDP;unicast;mode=record;server_port=%d;control_port=%d;timing_port=%d' % tuple(s.getsockname()[1] for s in (self.audio, self.control, self.timing)))
                    elif method == 'RECORD':
                        extra.append('Audio-Latency: 4410')
                    elif method == 'SET_PARAMETER' and b'volume:' in body:
                        self.volume = float(body.split(b'volume:')[1].strip())
                    elif method == 'GET_PARAMETER':
                        response = b'volume: -15.0\r\n'
                        extra.append('Content-Type: text/parameters')
                    elif method not in ('POST', 'SET_PARAMETER', 'FLUSH', 'TEARDOWN'):
                        raise RuntimeError('Unexpected RTSP method ' + method)
                    reply = 'RTSP/1.0 200 OK\r\nCSeq: %s\r\n%s\r\nContent-Length: %d\r\n\r\n' % (headers['cseq'], '\r\n'.join(extra), len(response))
                    conn.sendall(reply.encode() + response)
                    if method == 'TEARDOWN':
                        break
        except Exception as exc:
            self.errors.append(repr(exc))

    def receive(self):
        for sock in select.select([self.audio, self.control, self.timing], [], [], 0.05)[0]:
            packet, peer = sock.recvfrom(65536)
            if sock is self.audio:
                self.packets.append(packet)
            elif sock is self.timing and len(packet) >= 32:
                now = time.time() + 2208988800
                stamp = struct.pack('!II', int(now), int((now % 1) * 2**32))
                sock.sendto(b'\x80\xd3' + packet[2:4] + b'\0' * 4 + packet[24:32] + stamp + stamp, peer)

    def close(self):
        for sock in (self.listener, self.audio, self.control, self.timing):
            sock.close()


def decode_audio(packets, sdp, directory, direct):
    decoder = shutil.which('ffmpeg')
    if not decoder:
        return 'ALAC payload captured; optional ffmpeg unavailable, samples not decoded'
    fmt = re.search(rb'a=fmtp:\d+ (\d+) (\d+) (\d+) (\d+) (\d+) (\d+) (\d+) (\d+) (\d+) (\d+) (\d+)', sdp)
    if not fmt:
        raise AssertionError('Missing ALAC fmtp: ' + repr(sdp))
    frames, version, depth, pb, mb, kb, channels, maxrun, maxbytes, bitrate, rate = map(int, fmt.groups())
    assert (depth, channels, rate) == (16, 2, 44100)
    payloads = [packet[12:] for packet in packets]
    def chunk(name, body):
        return name + struct.pack('!q', len(body)) + body
    def varint(value):
        encoded = [value & 127]
        while value > 127:
            value >>= 7
            encoded.insert(0, (value & 127) | 128)
        return bytes(encoded)
    cookie = struct.pack('!IBBBBBBHIII', frames, version, depth, pb, mb, kb, channels, maxrun, maxbytes, bitrate, rate)
    description = struct.pack('!d4sIIIII', rate, b'alac', 0, 0, frames, channels, depth)
    packet_table = struct.pack('!qqii', len(payloads), len(payloads) * frames, 0, 0) + b''.join(varint(len(p)) for p in payloads)
    caf = Path(directory) / 'received.caf'
    caf.write_bytes(b'caff\0\1\0\0' + chunk(b'desc', description) + chunk(b'kuki', cookie) + chunk(b'pakt', packet_table) + chunk(b'data', b'\0' * 4 + b''.join(payloads)))
    wav = Path(directory) / 'received.wav'
    result = subprocess.run([decoder, '-v', 'error', '-i', str(caf), '-c:a', 'pcm_s16le', str(wav)], capture_output=True, text=True, timeout=10)
    assert result.returncode == 0, 'ALAC decode failed: ' + result.stderr
    with wave.open(str(wav), 'rb') as audio:
        assert (audio.getnchannels(), audio.getsampwidth(), audio.getframerate()) == (2, 2, 44100)
        pcm = audio.readframes(audio.getnframes())
    values = struct.unpack('<%dh' % (len(pcm) // 2), pcm)
    assert len(values) > 44100 * 2
    assert all(a == b for a, b in zip(values[::2], values[1::2])), 'Stereo channels differ'
    mono = values[::2]
    if direct:
        expected = tuple(round(9000 * math.sin(2 * math.pi * 440 * i / 44100)) for i in range(44100 * 4))
        assert mono[:len(expected)] == expected, 'Decoded audio differs from source PCM'
        assert not any(mono[len(expected):]), 'Final packet padding is not silence'
    active = [value for value in mono if abs(value) > 100]
    assert len(active) > 44100, 'Audio is silent'
    crossings = sum(a <= 0 < b for a, b in zip(mono, mono[1:]))
    frequency = crossings / (len(mono) / 44100)
    assert 400 < frequency < 480, 'Expected 440 Hz tone, decoded %.2f Hz' % frequency
    return 'decoded %d stereo samples, %.2f Hz, peak %d' % (len(mono), frequency, max(map(abs, mono)))


def main():
    if len(sys.argv) not in (2, 3):
        raise SystemExit('usage: python3 tests/raop.py cliairplay [station_airplay]')
    sender = str(Path(sys.argv[1]).resolve())
    assert hashlib.sha256(Path(sender).read_bytes()).hexdigest() == EXPECTED_SHA, 'Sender SHA-256 mismatch'
    receiver = Receiver()
    logs = []
    connected = threading.Event()
    eof = threading.Event()
    with tempfile.TemporaryDirectory(prefix='raop-local-') as directory:
        fifo = Path(directory) / 'commands'
        os.mkfifo(fifo)
        # Keeping the FIFO open in both directions prevents writer/read-open deadlock.
        command_fd = os.open(fifo, os.O_RDWR | os.O_NONBLOCK)
        port = str(receiver.listener.getsockname()[1])
        if len(sys.argv) == 3:
            args = [str(Path(sys.argv[2]).resolve()), 'tone', '--sender', sender, '--protocol', 'raop', '--port', port, '127.0.0.1']
        else:
            args = [sender, '--if', '127.0.0.1', '--protocol', 'raop', '--port', port, '--volume', '30', '--cmdpipe', str(fifo), '127.0.0.1']
        proc = subprocess.Popen(args, stdin=subprocess.PIPE if len(sys.argv) == 2 else subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        def read_logs():
            for line in iter(proc.stdout.readline, b''):
                logs.append(line.decode(errors='replace').rstrip())
                if b'[STATUS] connected' in line:
                    connected.set()
                if b'[STATUS] eof' in line:
                    eof.set()
        reader = threading.Thread(target=read_logs, daemon=True)
        reader.start()
        def feed():
            try:
                pcm = b''.join(struct.pack('<hh', *([round(9000 * math.sin(2 * math.pi * 440 * i / 44100))] * 2)) for i in range(44100 * 4))
                proc.stdin.write(pcm)
                proc.stdin.close()
            except BrokenPipeError:
                pass
        if len(sys.argv) == 2:
            threading.Thread(target=feed, daemon=True).start()
        deadline = time.monotonic() + 18
        started = False
        stopped = False
        try:
            while time.monotonic() < deadline:
                receiver.receive()
                if connected.is_set() and not started and len(sys.argv) == 2:
                    os.write(command_fd, b'START_UNIX_MS=0\nACTION=START\n')
                    started = True
                if eof.is_set() and not stopped and len(sys.argv) == 2:
                    os.write(command_fd, b'ACTION=STOP\n')
                    stopped = True
                if proc.poll() is not None:
                    for _ in range(5):
                        receiver.receive()
                    break
            if proc.poll() is None:
                proc.terminate()
                proc.wait(timeout=5)
                raise AssertionError('Sender timed out')
            reader.join(timeout=2)
            assert proc.returncode == 0, 'Sender exit %d' % proc.returncode
            assert not receiver.errors, receiver.errors
            required = ['POST', 'ANNOUNCE', 'SETUP', 'RECORD', 'SET_PARAMETER', 'TEARDOWN']
            assert all(method in receiver.requests for method in required), receiver.requests
            assert receiver.requests.index('ANNOUNCE') < receiver.requests.index('SETUP') < receiver.requests.index('RECORD'), receiver.requests
            assert receiver.volume is not None and -144 <= receiver.volume <= 0, receiver.volume
            if len(sys.argv) == 2:
                assert receiver.volume == -21.0, receiver.volume
            packets = receiver.packets
            assert len(packets) >= 400, 'Only %d RTP packets' % len(packets)
            decoded = [struct.unpack('!BBHII', packet[:12]) for packet in packets]
            assert all(v >> 6 == 2 and pt & 127 == 96 for v, pt, seq, ts, ssrc in decoded)
            assert len({header[4] for header in decoded}) == 1, 'SSRC changed'
            assert all((b[2] - a[2]) % 65536 == 1 for a, b in zip(decoded, decoded[1:])), 'RTP sequence gap'
            assert all((b[3] - a[3]) % 2**32 == 352 for a, b in zip(decoded, decoded[1:])), 'RTP timestamp gap'
            summary = decode_audio(packets, receiver.sdp, directory, len(sys.argv) == 2)
            print('PASS: RTSP %s; volume %.2f dB; %d consecutive RTP packets; %s' % (' -> '.join(receiver.requests), receiver.volume, len(packets), summary))
        except Exception:
            print('\n'.join(logs), file=sys.stderr)
            print('RTSP:', receiver.requests, 'packets:', len(receiver.packets), 'errors:', receiver.errors, file=sys.stderr)
            raise
        finally:
            if proc.poll() is None:
                proc.kill()
                proc.wait()
            os.close(command_fd)
            receiver.close()


if __name__ == '__main__':
    main()
