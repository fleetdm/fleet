import { fireEvent, render, screen } from "@testing-library/react";
import React from "react";

import Pagination, { getPageSlots } from "./Pagination";

describe("Pagination", () => {
  const defaultProps = {
    onNextPage: jest.fn(),
    onPrevPage: jest.fn(),
  };

  it("renders the pagination buttons and applies custom className when provided", () => {
    const customClass = "custom-pagination";
    render(<Pagination {...defaultProps} className={customClass} />);

    const prevButton = screen.getByText("Previous");
    const nextButton = screen.getByText("Next");

    expect(prevButton).toBeInTheDocument();
    expect(nextButton).toBeInTheDocument();

    // Find the parent container of the buttons
    const paginationContainer = prevButton.closest(`.pagination`);

    expect(paginationContainer).toHaveClass(customClass);
    expect(paginationContainer).toHaveClass("pagination"); // Check for the base class as well
  });

  it("disables the previous button when disablePrev is true and same for next button", () => {
    render(<Pagination {...defaultProps} disablePrev disableNext />);

    const prevButton = screen.getByRole("button", { name: /previous/i });
    const nextButton = screen.getByRole("button", { name: /next/i });

    expect(prevButton).toBeDisabled();
    expect(nextButton).toBeDisabled();
  });

  it("calls onPrevPage when the previous button is clicked and same for onNextPage", () => {
    const onPrevPageMock = jest.fn();
    const onNextPageMock = jest.fn();

    render(
      <Pagination
        {...defaultProps}
        onPrevPage={onPrevPageMock}
        onNextPage={onNextPageMock}
      />
    );

    const prevButton = screen.getByText("Previous");
    fireEvent.click(prevButton);
    const nextButton = screen.getByText("Next");
    fireEvent.click(nextButton);

    expect(onPrevPageMock).toHaveBeenCalledTimes(1);
    expect(onNextPageMock).toHaveBeenCalledTimes(1);
  });

  it("does not render pagination if hidePagination is true", () => {
    render(<Pagination {...defaultProps} hidePagination />);

    const prevButton = screen.queryByText("Previous");
    const nextButton = screen.queryByText("Next");

    expect(prevButton).not.toBeInTheDocument();
    expect(nextButton).not.toBeInTheDocument();
  });

  it("renders a range and page numbers in numbered mode", () => {
    const onPageChange = jest.fn();
    render(
      <Pagination
        {...defaultProps}
        pageIndex={1}
        pageSize={6}
        totalCount={397}
        onPageChange={onPageChange}
      />
    );

    expect(screen.getByText("7–12 of 397")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Page 2" })).toHaveAttribute(
      "aria-current",
      "page"
    );

    fireEvent.click(screen.getByRole("button", { name: "Page 67" }));
    expect(onPageChange).toHaveBeenCalledWith(66);
  });

  it("disables the next button on the last numbered page", () => {
    render(
      <Pagination
        {...defaultProps}
        pageIndex={1}
        pageSize={6}
        totalCount={10}
        onPageChange={jest.fn()}
      />
    );

    expect(screen.getByText("7–10 of 10")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();
  });
});

describe("getPageSlots", () => {
  it("lists every page when there are 7 or fewer", () => {
    expect(getPageSlots(1, 1)).toEqual([1]);
    expect(getPageSlots(4, 7)).toEqual([1, 2, 3, 4, 5, 6, 7]);
  });

  it("shows the first pages near the start", () => {
    expect(getPageSlots(1, 20)).toEqual([1, 2, 3, 4, "ellipsis-end", 20]);
    expect(getPageSlots(4, 20)).toEqual([1, 2, 3, 4, 5, "ellipsis-end", 20]);
  });

  it("shows the current page and its neighbors in the middle", () => {
    expect(getPageSlots(10, 20)).toEqual([
      1,
      "ellipsis-start",
      9,
      10,
      11,
      "ellipsis-end",
      20,
    ]);
  });

  it("shows the last pages near the end", () => {
    expect(getPageSlots(17, 20)).toEqual([
      1,
      "ellipsis-start",
      16,
      17,
      18,
      19,
      20,
    ]);
    expect(getPageSlots(20, 20)).toEqual([1, "ellipsis-start", 17, 18, 19, 20]);
  });
});
