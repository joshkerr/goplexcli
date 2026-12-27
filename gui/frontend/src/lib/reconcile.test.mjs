import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import ts from "typescript";

// Same transpilation approach as gridScroll.test.mjs: compile the TS source
// with the project's compiler so tests run on Node 20 without a bundler.
const { outputText } = ts.transpileModule(
  readFileSync(new URL("./reconcile.ts", import.meta.url), "utf8"),
  { compilerOptions: { module: ts.ModuleKind.ESNext } },
);
const { deepEqual, reconcileCards, statusEqual } = await import(
  `data:text/javascript;base64,${Buffer.from(outputText).toString("base64")}`
);

const card = (key, progressPct = 0) => ({
  key,
  type: "movie",
  title: key,
  year: 2000,
  displayTitle: key,
  thumbURL: `/posters/${key}`,
  progressPct,
  viewCount: 0,
  episodeCount: 0,
  newCount: 0,
});

test("reconcileCards returns prev when nothing changed", () => {
  const prev = [card("a"), card("b")];
  const next = [card("a"), card("b")];
  assert.equal(reconcileCards(prev, next), prev);
});

test("reconcileCards preserves references for unchanged cards", () => {
  const prev = [card("a"), card("b"), card("c")];
  const next = [card("a"), card("b", 42), card("c")];
  const got = reconcileCards(prev, next);
  assert.notEqual(got, prev);
  assert.equal(got[0], prev[0]);
  assert.equal(got[2], prev[2]);
  assert.equal(got[1], next[1]);
});

test("reconcileCards follows reorders and handles empty lists", () => {
  const prev = [card("a"), card("b")];
  const got = reconcileCards(prev, [card("b"), card("a")]);
  assert.equal(got[0], prev[1]);
  assert.equal(got[1], prev[0]);
  const empty = [];
  assert.equal(reconcileCards(empty, []), empty);
});

test("deepEqual compares nested arrays and objects by structure", () => {
  assert.equal(deepEqual({ a: [1, { b: 2 }] }, { a: [1, { b: 2 }] }), true);
  assert.equal(deepEqual({ a: [1, 2] }, { a: [2, 1] }), false);
  assert.equal(deepEqual({ a: 1 }, { a: 1, b: 2 }), false);
  assert.equal(deepEqual(["x", null], ["x", null]), true);
  assert.equal(deepEqual(null, null), true);
  assert.equal(deepEqual(1, "1"), false);
});

test("statusEqual ignores fresh objects with equal values", () => {
  const a = { serverNames: ["s1"], libraryNames: null };
  const b = { serverNames: ["s1"], libraryNames: null };
  assert.equal(statusEqual({ ...a, cacheCount: 1 }, { ...b, cacheCount: 1 }), true);
  assert.equal(statusEqual({ ...a, cacheCount: 1 }, { ...b, cacheCount: 2 }), false);
  assert.equal(statusEqual(null, null), true);
});
