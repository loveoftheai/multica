import { describe, expect, it } from "vitest";
import { ApiError } from "../api";
import { authInitFailureLogLevel } from "./auth-initializer";

describe("authInitFailureLogLevel", () => {
  it("treats unauthorized cookie auth initialization as informational", () => {
    expect(authInitFailureLogLevel(new ApiError("missing authorization", 401, "Unauthorized"))).toBe("info");
  });

  it("keeps unexpected auth initialization failures as errors", () => {
    expect(authInitFailureLogLevel(new ApiError("server error", 500, "Internal Server Error"))).toBe("error");
    expect(authInitFailureLogLevel(new Error("network failed"))).toBe("error");
  });
});
