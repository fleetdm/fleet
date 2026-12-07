import React from "react";
import { useQuery } from "react-query";

import Card from "components/Card";
import DataError from "components/DataError";
import MainContent from "components/MainContent";
import Spinner from "components/Spinner";
import cryptoHealthAPI, {
  ICryptoHealthScan,
} from "services/entities/crypto_health";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";

const baseClass = "crypto-health-page";

const GRADE_COLORS: Record<string, string> = {
  A: "var(--ui-success)",
  B: "var(--ui-success)",
  C: "var(--ui-warning)",
  D: "var(--ui-error)",
  F: "var(--ui-error)",
};

interface IStatRowProps {
  label: string;
  value: number;
}

const StatRow = ({ label, value }: IStatRowProps) => (
  <tr>
    <td className={`${baseClass}__stat-label`}>{label}</td>
    <td className={`${baseClass}__stat-value`}>{value.toLocaleString()}</td>
  </tr>
);

const CryptoHealthPage = (): JSX.Element => {
  const {
    data: scan,
    isLoading,
    isError,
  } = useQuery<ICryptoHealthScan>(
    ["cryptoHealthResults"],
    () => cryptoHealthAPI.getLatestScan(),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
    }
  );

  const renderContent = () => {
    if (isLoading) {
      return <Spinner />;
    }

    if (isError) {
      return <DataError />;
    }

    if (!scan) {
      return (
        <Card className={`${baseClass}__empty-card`} paddingSize="xxlarge">
          <p className={`${baseClass}__empty-text`}>
            No CryptoHealth scan results yet. Run a scan to see your
            certificate health grade.
          </p>
        </Card>
      );
    }

    const gradeColor = GRADE_COLORS[scan.grade] || "var(--ui-fleet-black-75)";

    return (
      <div className={`${baseClass}__content`}>
        <Card className={`${baseClass}__grade-card`} paddingSize="xlarge">
          <div className={`${baseClass}__grade-section`}>
            <div
              className={`${baseClass}__grade-letter`}
              style={{ color: gradeColor }}
            >
              {scan.grade}
            </div>
            <div className={`${baseClass}__grade-label`}>
              CryptoHealth grade
            </div>
            <div className={`${baseClass}__scan-date`}>
              Last scan: {new Date(scan.created_at).toLocaleDateString()}
            </div>
          </div>
        </Card>
        <Card className={`${baseClass}__stats-card`} paddingSize="xlarge">
          <h2 className={`${baseClass}__stats-heading`}>
            Certificate summary
          </h2>
          <table className={`${baseClass}__stats-table`}>
            <tbody>
              <StatRow label="Total hosts scanned" value={scan.total_hosts} />
              <StatRow
                label="Total certificates"
                value={scan.total_certs}
              />
              <StatRow label="Expired" value={scan.expired} />
              <StatRow
                label="Expiring within 30 days"
                value={scan.expiring_soon_30}
              />
              <StatRow
                label="Expiring within 90 days"
                value={scan.expiring_soon_90}
              />
              <StatRow label="Weak algorithm" value={scan.weak_algorithm} />
              <StatRow label="Weak key" value={scan.weak_key} />
              <StatRow label="Self-signed" value={scan.self_signed} />
            </tbody>
          </table>
        </Card>
      </div>
    );
  };

  return (
    <MainContent className={baseClass}>
      <div className={`${baseClass}__wrapper`}>
        <h1 className={`${baseClass}__title`}>CryptoHealth</h1>
        {renderContent()}
      </div>
    </MainContent>
  );
};

export default CryptoHealthPage;
