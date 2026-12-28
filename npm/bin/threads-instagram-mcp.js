#!/usr/bin/env node
"use strict";

const crypto = require("crypto");
const fs = require("fs");
const http = require("http");
const https = require("https");
const os = require("os");
const path = require("path");
const zlib = require("zlib");
const { spawn } = require("child_process");

const pkg = require("../package.json");

const BINARY_BASE = "threads-instagram-mcp";

const PLATFORM_MAP = {
  darwin: "darwin",
  linux: "linux",
  win32: "windows",
};

const ARCH_MAP = {
  x64: "amd64",
  arm64: "arm64",
};

function assetName(platform, arch) {
  const goos = PLATFORM_MAP[platform];
  const goarch = ARCH_MAP[arch];
  if (!goos || !goarch) {
    throw new Error(`unsupported platform ${platform}/${arch}`);
  }
  const ext = platform === "win32" ? ".zip" : ".tar.gz";
  return `${BINARY_BASE}_${goos}_${goarch}${ext}`;
}

function binaryName(platform) {
  return platform === "win32" ? `${BINARY_BASE}.exe` : BINARY_BASE;
}

function downloadBuffer(urlStr, redirectsLeft = 5) {
  return new Promise((resolve, reject) => {
    const parsed = new URL(urlStr);
    const client = parsed.protocol === "http:" ? http : https;
    const req = client.get(parsed, { headers: { "User-Agent": `${BINARY_BASE}/${pkg.version}` } }, (res) => {
      if (
        res.statusCode >= 300 &&
        res.statusCode < 400 &&
        res.headers.location &&
        redirectsLeft > 0
      ) {
        res.resume();
        const nextUrl = new URL(res.headers.location, parsed).toString();
        downloadBuffer(nextUrl, redirectsLeft - 1).then(resolve, reject);
        return;
      }
      if (res.statusCode !== 200) {
        res.resume();
        reject(new Error(`HTTP ${res.statusCode} fetching ${urlStr}`));
        return;
      }
      const chunks = [];
      res.on("data", (chunk) => chunks.push(chunk));
      res.on("end", () => resolve(Buffer.concat(chunks)));
      res.on("error", reject);
    });
    req.on("error", reject);
  });
}

function parseChecksum(checksumsText, filename) {
  const lines = checksumsText.split(/\r?\n/);
  for (const line of lines) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    const match = trimmed.match(/^([0-9a-fA-F]{64})\s+\*?(.+)$/);
    if (match && match[2].trim() === filename) {
      return match[1].toLowerCase();
    }
  }
  throw new Error(`checksum not found for ${filename}`);
}

function sha256Hex(buf) {
  return crypto.createHash("sha256").update(buf).digest("hex").toLowerCase();
}

function extractTarGz(gzBuf, targetName) {
  const tar = zlib.gunzipSync(gzBuf);
  let offset = 0;
  while (offset + 512 <= tar.length) {
    const header = tar.subarray(offset, offset + 512);
    let allZero = true;
    for (let i = 0; i < 512; i++) {
      if (header[i] !== 0) {
        allZero = false;
        break;
      }
    }
    if (allZero) break;

    const rawName = header.subarray(0, 100).toString("utf8").replace(/\0.*$/, "");
    const rawPrefix = header.subarray(345, 500).toString("utf8").replace(/\0.*$/, "");
    const fullName = rawPrefix ? `${rawPrefix}/${rawName}` : rawName;
    const sizeOctal = header.subarray(124, 136).toString("utf8").replace(/\0.*$/, "").trim();
    const size = parseInt(sizeOctal || "0", 8);
    const typeFlag = header[156];

    offset += 512;
    const fileData = tar.subarray(offset, offset + size);
    const base = path.posix.basename(fullName);
    if ((typeFlag === 0 || typeFlag === 48) && base === targetName) {
      return Buffer.from(fileData);
    }
    const padded = Math.ceil(size / 512) * 512;
    offset += padded;
  }
  throw new Error(`binary ${targetName} not found in tar.gz archive`);
}

function extractZip(zipBuf, targetName) {
  let eocdOffset = -1;
  const minOffset = Math.max(0, zipBuf.length - 65557);
  for (let i = zipBuf.length - 22; i >= minOffset; i--) {
    if (zipBuf.readUInt32LE(i) === 0x06054b50) {
      eocdOffset = i;
      break;
    }
  }
  if (eocdOffset < 0) {
    throw new Error("invalid zip archive: missing EOCD");
  }
  const cdSize = zipBuf.readUInt32LE(eocdOffset + 12);
  const cdOffset = zipBuf.readUInt32LE(eocdOffset + 16);
  let pos = cdOffset;
  const cdEnd = cdOffset + cdSize;
  while (pos + 46 <= cdEnd) {
    if (zipBuf.readUInt32LE(pos) !== 0x02014b50) {
      throw new Error("invalid zip central directory header");
    }
    const method = zipBuf.readUInt16LE(pos + 10);
    const compSize = zipBuf.readUInt32LE(pos + 20);
    const nameLen = zipBuf.readUInt16LE(pos + 28);
    const extraLen = zipBuf.readUInt16LE(pos + 30);
    const commentLen = zipBuf.readUInt16LE(pos + 32);
    const localHeaderOffset = zipBuf.readUInt32LE(pos + 42);
    const entryName = zipBuf.subarray(pos + 46, pos + 46 + nameLen).toString("utf8");
    pos += 46 + nameLen + extraLen + commentLen;

    if (path.posix.basename(entryName) === targetName) {
      if (zipBuf.readUInt32LE(localHeaderOffset) !== 0x04034b50) {
        throw new Error("invalid zip local file header");
      }
      const lNameLen = zipBuf.readUInt16LE(localHeaderOffset + 26);
      const lExtraLen = zipBuf.readUInt16LE(localHeaderOffset + 28);
      const dataStart = localHeaderOffset + 30 + lNameLen + lExtraLen;
      const compData = zipBuf.subarray(dataStart, dataStart + compSize);
      if (method === 0) {
        return Buffer.from(compData);
      }
      if (method === 8) {
        return zlib.inflateRawSync(compData);
      }
      throw new Error(`unsupported zip compression method ${method}`);
    }
  }
  throw new Error(`binary ${targetName} not found in zip archive`);
}

function getCacheRoot() {
  if (process.env.THREADS_INSTAGRAM_MCP_CACHE_DIR) {
    return process.env.THREADS_INSTAGRAM_MCP_CACHE_DIR;
  }
  return path.join(os.homedir(), ".cache", BINARY_BASE);
}

function getDownloadBase(version) {
  if (process.env.THREADS_INSTAGRAM_MCP_DOWNLOAD_BASE) {
    return process.env.THREADS_INSTAGRAM_MCP_DOWNLOAD_BASE.replace(/\/+$/, "");
  }
  return `https://github.com/salacoste/threads-instagram-mcp/releases/download/v${version}`;
}

async function ensureBinary() {
  const platform = process.env.THREADS_INSTAGRAM_MCP_PLATFORM || process.platform;
  const arch = process.env.THREADS_INSTAGRAM_MCP_ARCH || process.arch;
  const version = pkg.version;
  const asset = assetName(platform, arch);
  const binFile = binaryName(platform);

  const cacheRoot = getCacheRoot();
  const versionDir = path.join(cacheRoot, `v${version}`);
  const binPath = path.join(versionDir, binFile);

  if (fs.existsSync(binPath)) {
    return binPath;
  }

  const base = getDownloadBase(version);
  const [checksumsBuf, archiveBuf] = await Promise.all([
    downloadBuffer(`${base}/checksums.txt`),
    downloadBuffer(`${base}/${asset}`),
  ]);

  const expected = parseChecksum(checksumsBuf.toString("utf8"), asset);
  const actual = sha256Hex(archiveBuf);
  if (actual !== expected) {
    fs.rmSync(versionDir, { recursive: true, force: true });
    throw new Error(`checksum mismatch for ${asset}: expected ${expected}, got ${actual}`);
  }

  const extracted =
    platform === "win32"
      ? extractZip(archiveBuf, binFile)
      : extractTarGz(archiveBuf, binFile);

  fs.mkdirSync(versionDir, { recursive: true });
  const tmpPath = path.join(versionDir, `${binFile}.tmp.${process.pid}`);
  try {
    fs.writeFileSync(tmpPath, extracted);
    if (platform !== "win32") {
      fs.chmodSync(tmpPath, 0o755);
    }
    fs.renameSync(tmpPath, binPath);
  } catch (err) {
    fs.rmSync(tmpPath, { force: true });
    fs.rmSync(versionDir, { recursive: true, force: true });
    throw err;
  }
  return binPath;
}

async function main() {
  let binPath;
  try {
    binPath = await ensureBinary();
  } catch (err) {
    process.stderr.write(`${err.message}\n`);
    process.exit(1);
  }

  const child = spawn(binPath, process.argv.slice(2), {
    stdio: "inherit",
  });

  const forwardSignal = (sig) => {
    if (!child.killed) {
      child.kill(sig);
    }
  };
  process.on("SIGINT", () => forwardSignal("SIGINT"));
  process.on("SIGTERM", () => forwardSignal("SIGTERM"));

  child.on("error", (err) => {
    process.stderr.write(`failed to execute ${binPath}: ${err.message}\n`);
    process.exit(1);
  });

  child.on("exit", (code, signal) => {
    if (signal) {
      process.kill(process.pid, signal);
      return;
    }
    process.exit(code === null ? 1 : code);
  });
}

if (require.main === module) {
  main();
}

module.exports = {
  assetName,
  binaryName,
  parseChecksum,
  sha256Hex,
  extractTarGz,
  extractZip,
};
