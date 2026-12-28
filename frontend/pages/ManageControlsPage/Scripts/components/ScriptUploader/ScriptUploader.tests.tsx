import { screen } from "@testing-library/react";
import React from "react";

import { createCustomRenderer } from "test/test-utils";

import ScriptUploader from "./ScriptUploader";

const render = createCustomRenderer();

describe("ScriptUploader", () => {
  it("shows the Python icon for a selected script with an upper-case .PY extension", () => {
    render(<ScriptUploader selectedFile={new File(["x"], "HELLO.PY")} />);

    expect(screen.getByText("HELLO.PY")).toBeInTheDocument();
    expect(screen.getByTestId("file-py-graphic")).toBeInTheDocument();
    expect(screen.queryByTestId("file-sh-graphic")).not.toBeInTheDocument();
  });
});
