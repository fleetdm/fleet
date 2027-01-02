import { screen } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React from "react";
import { ErrorBoundary } from "react-error-boundary";
import { QueryClient, QueryClientProvider } from "react-query";

import createMockConfig from "__mocks__/configMock";
import createMockUser from "__mocks__/userMock";
import QueryProvider from "context/query";
import mockServer from "test/mock-server";
import {
  baseUrl,
  createCustomRenderer,
  createMockLocation,
  createMockRouter,
} from "test/test-utils";

import EditQueryPage from "./EditQueryPage";

describe("EditQueryPage", () => {
  it("shows the error page without retrying a missing report", async () => {
    const renderPage = createCustomRenderer({
      context: {
        app: {
          config: createMockConfig(),
          currentUser: createMockUser({ global_role: "admin" }),
          isOnGlobalTeam: true,
          isGlobalAdmin: true,
          setConfig: jest.fn(),
          setCurrentTeam: jest.fn(),
        },
      },
    });
    let reportCalls = 0;
    mockServer.use(
      http.get(baseUrl("/config"), () => HttpResponse.json(createMockConfig())),
      http.get(baseUrl("/status/live_query"), () => HttpResponse.json({})),
      http.get(baseUrl("/reports/999"), () => {
        reportCalls += 1;
        return new HttpResponse(null, { status: 404 });
      })
    );

    // The shared renderer disables retries. Use React Query's defaults here.
    renderPage(
      <QueryClientProvider client={new QueryClient()}>
        <ErrorBoundary fallback={<div>error page</div>}>
          <QueryProvider>
            <EditQueryPage
              router={createMockRouter()}
              params={{ id: "999" }}
              location={{
                ...createMockLocation({ pathname: "/reports/999/edit" }),
                query: { host_id: "" },
              }}
            />
          </QueryProvider>
        </ErrorBoundary>
      </QueryClientProvider>
    );

    expect(await screen.findByText("error page")).toBeInTheDocument();
    expect(reportCalls).toBe(1);
  });
});
