import { http, HttpResponse } from "msw";

import sendRequest, {
  sendRequestWithHeaders,
  sendRequestWithProgress,
  sendRequestWithProgressAndHeaders,
} from "services";
import mdmAPI from "services/entities/mdm";
import softwareAPI from "services/entities/software";
import mockServer from "test/mock-server";
import { baseUrl } from "test/test-utils";

const STORAGE_URL = "https://storage.example/uploads/up1";

// Records the presign body, the storage PUT's auth header, and the
// registration form so each test can assert which path ran.
const setup = (
  registerPath: string,
  method: "post" | "patch" = "post",
  { presignStatus = 200, storage = "ok" as "ok" | "403" | "network" } = {}
) => {
  const seen: {
    presign?: unknown;
    storageAuth?: string | null;
    form?: FormData;
  } = {};
  mockServer.use(
    http.post(baseUrl("/staged_upload"), async ({ request }) => {
      seen.presign = await request.json();
      return presignStatus === 200
        ? HttpResponse.json({ upload_id: "up1", url: STORAGE_URL })
        : HttpResponse.json(
            {
              errors: [
                { name: "base", reason: "Direct upload isn't available." },
              ],
            },
            { status: presignStatus }
          );
    }),
    http.put(STORAGE_URL, ({ request }) => {
      seen.storageAuth = request.headers.get("Authorization");
      if (storage === "network") return HttpResponse.error();
      return new HttpResponse(null, { status: storage === "ok" ? 200 : 403 });
    }),
    http[method](baseUrl(registerPath), async ({ request }) => {
      seen.form = await request.formData();
      return HttpResponse.json({ software_package: { title_id: 1 } });
    })
  );
  return seen;
};

describe("request path guard", () => {
  const senders: [string, (path: string) => Promise<unknown>][] = [
    ["sendRequest", (path) => sendRequest("POST", path)],
    ["sendRequestWithHeaders", (path) => sendRequestWithHeaders("POST", path)],
    [
      "sendRequestWithProgress",
      (path) => sendRequestWithProgress({ method: "POST", path }),
    ],
    [
      "sendRequestWithProgressAndHeaders",
      (path) => sendRequestWithProgressAndHeaders({ method: "POST", path }),
    ],
  ];

  const unsafePaths = [
    "/latest/fleet/device/../hosts/5/wipe?\\..\\token/setup_experience/status",
    "/latest/fleet/hosts/7/commands/../../../fleets/2",
    "/latest/fleet/device/..%2Fhosts\\..\\token",
    "/latest/fleet/device/./token",
    "/latest/fleet/device/%2e%2E/hosts",
    "/latest/fleet/device/.%2e/hosts",
    "/latest/fleet/device/.\t./hosts",
    "/latest/fleet/device/..",
    "/latest/fleet/device/..#fragment",
  ];

  it.each(senders)(
    "%s rejects unsafe paths without sending",
    async (_, send) => {
      let requests = 0;
      mockServer.use(
        http.all("*", () => {
          requests += 1;
          return HttpResponse.json({});
        })
      );
      await Promise.all(
        unsafePaths.map((path) =>
          expect(send(path)).rejects.toThrow("invalid path")
        )
      );
      expect(requests).toBe(0);
    }
  );

  it.each(senders)("%s allows dots outside path segments", async (_, send) => {
    const seen: string[] = [];
    mockServer.use(
      http.post(baseUrl("/hosts/1/files/a..b.txt"), ({ request }) => {
        seen.push(new URL(request.url).search);
        return HttpResponse.json({});
      })
    );
    await send("/latest/fleet/hosts/1/files/a..b.txt?query=../x\\y");
    expect(seen).toHaveLength(1);
  });
});

const file = new File(["abc"], "a.pkg");

describe("direct upload to storage", () => {
  it("add package uploads to storage, then registers the upload id", async () => {
    const seen = setup("/software/package");
    await softwareAPI.addSoftwarePackage({
      data: { software: file, selfService: false } as never,
      teamId: 3,
      directUpload: true,
    });
    expect(seen.presign).toEqual({
      target: "software_package",
      fleet_id: 3,
      size: 3,
    });
    expect(seen.storageAuth).toBeNull();
    expect(seen.form?.get("upload_id")).toBe("up1");
    expect(seen.form?.get("filename")).toBe("a.pkg");
    expect(seen.form?.has("software")).toBe(false);
  });

  it("add package sends the file to Fleet when direct upload is off", async () => {
    const seen = setup("/software/package");
    await softwareAPI.addSoftwarePackage({
      data: { software: file, selfService: false } as never,
      teamId: 3,
    });
    expect(seen.presign).toBeUndefined();
    expect(seen.form?.has("software")).toBe(true);
    expect(seen.form?.has("upload_id")).toBe(false);
  });

  it.each(["403", "network"] as const)(
    "a %s storage failure rejects without registering or sending the file to Fleet",
    async (storage) => {
      const seen = setup("/software/package", "post", { storage });
      await expect(
        softwareAPI.addSoftwarePackage({
          data: { software: file, selfService: false } as never,
          teamId: 3,
          directUpload: true,
        })
      ).rejects.toBeDefined();
      expect(seen.storageAuth).toBeNull();
      expect(seen.form).toBeUndefined();
    }
  );

  it("a failed upload URL request stops before the storage PUT", async () => {
    const seen = setup("/bootstrap", "post", { presignStatus: 400 });
    await expect(
      mdmAPI.uploadBootstrapPackage(file, 0, true)
    ).rejects.toMatchObject({ status: 400 });
    expect(seen.storageAuth).toBeUndefined();
    expect(seen.form).toBeUndefined();
  });

  it("edit package uploads a replacement file to storage", async () => {
    const seen = setup("/software/titles/5/packages/9", "patch");
    await softwareAPI.editSoftwarePackage({
      data: {
        software: file,
        selfService: false,
        targetType: "All hosts",
      } as never,
      orignalPackage: {} as never,
      softwareId: 5,
      packageId: 9,
      teamId: 3,
      directUpload: true,
    });
    expect(seen.form?.has("installer_id")).toBe(false);
    expect(seen.storageAuth).toBeNull();
    expect(seen.form?.get("upload_id")).toBe("up1");
    expect(seen.form?.get("filename")).toBe("a.pkg");
    expect(seen.form?.has("software")).toBe(false);
  });

  it("bootstrap package uploads to storage, then registers the upload id", async () => {
    const seen = setup("/bootstrap");
    await mdmAPI.uploadBootstrapPackage(file, 0, true);
    expect(seen.presign).toEqual({
      target: "bootstrap_package",
      fleet_id: 0,
      size: 3,
    });
    expect(seen.storageAuth).toBeNull();
    expect(seen.form?.get("upload_id")).toBe("up1");
    expect(seen.form?.get("filename")).toBe("a.pkg");
    expect(seen.form?.has("package")).toBe(false);
  });

  it("bootstrap package sends the file to Fleet when direct upload is off", async () => {
    const seen = setup("/bootstrap");
    await mdmAPI.uploadBootstrapPackage(file, 0);
    expect(seen.presign).toBeUndefined();
    expect(seen.form?.has("package")).toBe(true);
  });
});
