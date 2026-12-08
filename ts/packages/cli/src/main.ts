#!/usr/bin/env node
// Entry point of the `forge` binary: wires the real process streams to runCli.
import { runCli } from "./index.js";

process.exitCode = runCli(process.argv.slice(2), {
  out: (line) => process.stdout.write(`${line}\n`),
  err: (line) => process.stderr.write(`${line}\n`),
});
