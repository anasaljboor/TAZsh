import { fromBinary, toBinary, create } from "@bufbuild/protobuf";
import { expect, test } from "vitest";
import { ErrorCode, ErrorSchema } from "./gen/tazsh/v1/error_pb";

// The bridge carries protobuf bytes (spec 008): the frontend's types read what Go's gen/go writes.
// 08 0d = field 1 (code) = 13, 12 01 78 = field 2 (message) = "x": the bytes proto.Marshal gives for that Error.
test("generated types read and write the Go side's bytes", () => {
  const goBytes = new Uint8Array([0x08, 0x0d, 0x12, 0x01, 0x78]);
  const e = fromBinary(ErrorSchema, goBytes);
  expect(e.code).toBe(ErrorCode.KEY_FILE_UNREADABLE);
  expect(e.message).toBe("x");
  expect(toBinary(ErrorSchema, create(ErrorSchema, { code: ErrorCode.KEY_FILE_UNREADABLE, message: "x" }))).toEqual(goBytes);
});
