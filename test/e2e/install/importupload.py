#!/usr/bin/env python3
"""End-to-end test of getting backups into the import folder (ADM-MIG-06),
run as root on a server where XCP is installed: a 20 MB file uploaded in
chunks arrives whole (a chunk at the wrong offset is refused and says where
to go on), a file downloaded from an address arrives whole, partial files
are not listed, a name outside the folder or an address that is not http is
refused, an anonymous caller cannot upload, and deleting removes the file."""
import hashlib, http.server, json, os, threading, urllib.request

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
DIR = "/var/backups/xcp-import"
API = "https://127.0.0.1:2443/api/v1"


def put_chunk(upload_id, offset, data):
    req = urllib.request.Request(f"{API}/imports/uploads/{upload_id}?offset={offset}", data=data, method="PUT")
    req.add_header("Content-Type", "application/octet-stream")
    req.add_header("X-CSRF-Token", admin_session.csrf)
    try:
        with admin_session.opener.open(req) as r:
            return r.status, r.read().decode()
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode()


for n in ("upload-e2e.tar.gz", "fetch-e2e.tar.gz"):
    if os.path.exists(f"{DIR}/{n}"):
        os.remove(f"{DIR}/{n}")
data = os.urandom(20 << 20)
want = hashlib.sha256(data).hexdigest()

st, up = api("POST", "/imports/uploads")
check(st == 201 and up["chunk_max"] == 8 << 20, "an upload starts", f"{st} {up}")
size = up["chunk_max"]
st, body = put_chunk(up["id"], 0, data[:size])
check(st == 200, "the first chunk", f"{st} {body}")
st, body = put_chunk(up["id"], 0, data[:size])
check(st == 409 and f"has {size} bytes" in body, "a chunk at the wrong offset is refused and says where to go on", f"{st} {body}")
st, files = api("GET", "/imports/files")
check(not any(f["name"].startswith(".") for f in files["items"]), "a partial upload is not listed", str(files))
offset = size
while offset < len(data):
    st, body = put_chunk(up["id"], offset, data[offset:offset + size])
    offset = json.loads(body)["size"] if st == 200 else len(data) + 1
check(offset == len(data), "the other chunks", str(offset))
st, r = api("POST", f"/imports/uploads/{up['id']}/finish", {"name": "../escape.tar.gz"})
check(st == 400, "a name outside the folder is refused", f"{st} {r}")
st, r = api("POST", f"/imports/uploads/{up['id']}/finish", {"name": "upload-e2e.tar.gz"})
check(st == 200 and r["size"] == len(data), "the upload is named", f"{st} {r}")
got = hashlib.sha256(open(f"{DIR}/upload-e2e.tar.gz", "rb").read()).hexdigest()
check(got == want and os.stat(f"{DIR}/upload-e2e.tar.gz").st_uid == 0, "it arrived whole, owned by root", got)

# Download from an address: a small web server on this machine.
served = os.urandom(3 << 20)


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):  # noqa: N802 - the http.server name
        self.send_response(200)
        self.send_header("Content-Length", str(len(served)))
        self.end_headers()
        self.wfile.write(served)

    def log_message(self, *a):
        pass


srv = http.server.HTTPServer(("127.0.0.1", 18087), Handler)
threading.Thread(target=srv.serve_forever, daemon=True).start()
st, r = api("POST", "/imports/fetch", {"url": "file:///etc/shadow", "name": "x.tar.gz"})
check(st == 400, "an address that is not http is refused", f"{st} {r}")
st, r = api("POST", "/imports/fetch", {"url": "http://127.0.0.1:18087/backup.tar.gz?token=abc", "name": "fetch-e2e.tar.gz"})
job = wait_job(r["job_id"])
got = hashlib.sha256(open(f"{DIR}/fetch-e2e.tar.gz", "rb").read()).hexdigest() if os.path.exists(f"{DIR}/fetch-e2e.tar.gz") else ""
check(job["status"] == "succeeded" and got == hashlib.sha256(served).hexdigest(), "a download from an address arrives whole", str(job.get("error")))
srv.shutdown()
st, files = api("GET", "/imports/files")
names = {f["name"]: f["size"] for f in files["items"]}
check(names.get("upload-e2e.tar.gz") == len(data) and names.get("fetch-e2e.tar.gz") == len(served), "both are listed with their sizes", str(names))

# Only a logged-in admin (customers are refused by the route's role, see the unit tests).
st, _ = Session().call("POST", "/imports/uploads")
check(st == 401, "an anonymous caller cannot upload", str(st))

for n in ("upload-e2e.tar.gz", "fetch-e2e.tar.gz"):
    st, _ = api("DELETE", f"/imports/files/{n}")
    check(st == 204 and not os.path.exists(f"{DIR}/{n}"), f"deleting {n}", str(st))
finish()
