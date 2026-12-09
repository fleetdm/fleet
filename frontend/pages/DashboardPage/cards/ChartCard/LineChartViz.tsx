import { format, parseISO } from "date-fns";
import React, { useCallback, useMemo } from "react";
import {
  AreaChart,
  Area,
  XAxis,
  YAxis,
  CartesianGrid,
  Tooltip,
  ResponsiveContainer,
} from "recharts";

import { ILineChartPoint } from "interfaces/charts";

const baseClass = "chart-card";

interface ILineChartVizProps {
  data: ILineChartPoint[];
  selectedDays: number;
}

// CSS custom properties so recharts picks up the themed values for SVG paint.
const LINE_COLOR = "var(--core-fleet-green)";
const GRID_COLOR = "var(--ui-fleet-black-10)";

const dayKey = (timestamp: string) => format(parseISO(timestamp), "yyyy-MM-dd");

const formatYAxis = (value: number) =>
  value.toLocaleString(undefined, {
    notation: "compact",
    maximumFractionDigits: 1,
  });

const LineChartViz = ({
  data: allData,
  selectedDays,
}: ILineChartVizProps): JSX.Element => {
  // A request for sub-daily points asks for an extra day so the last
  // `selectedDays` local days are complete; drop the leading partial day(s).
  const data = useMemo(() => {
    const days = Array.from(new Set(allData.map((p) => dayKey(p.timestamp))));
    if (days.length <= selectedDays) return allData;
    const firstDay = days.sort()[days.length - selectedDays];
    return allData.filter((p) => dayKey(p.timestamp) >= firstDay);
  }, [allData, selectedDays]);

  const formatXAxis = useCallback(
    (timestamp: string) => {
      try {
        const date = parseISO(timestamp);
        return selectedDays === 1 ? format(date, "ha") : format(date, "MMM d");
      } catch {
        return "";
      }
    },
    [selectedDays]
  );

  const renderTooltip = useCallback((props: any) => {
    const { active, payload } = props;
    if (!active || !payload?.length) return null;
    const point = payload[0].payload as ILineChartPoint;
    if (point.value === null) return null;
    return (
      <div className={`${baseClass}__tooltip`}>
        <div className={`${baseClass}__tooltip-label`}>{point.label}</div>
        <div className={`${baseClass}__tooltip-value`}>
          {point.value.toLocaleString()} host{point.value === 1 ? "" : "s"}
        </div>
      </div>
    );
  }, []);

  // A chart of a few days labels every point.
  const tickInterval = Math.floor(data.length / 6);

  // With days missing, the line between two points is not data, so the points
  // that are get a mark.
  const hasGaps = data.some((point) => point.value === null);

  return (
    <div className={`${baseClass}__line-chart`}>
      <div className={`${baseClass}__line-chart-axis-title`}>Hosts</div>
      <ResponsiveContainer width="100%" height="100%" minHeight={195}>
        <AreaChart
          data={data}
          margin={{ top: 8, right: 0, bottom: 0, left: 0 }}
        >
          <CartesianGrid stroke={GRID_COLOR} vertical={false} />
          <XAxis
            dataKey="timestamp"
            tickFormatter={formatXAxis}
            interval={tickInterval}
            tick={{ fontSize: 12 }}
            tickMargin={12}
            tickLine={false}
            axisLine={{ stroke: GRID_COLOR }}
          />
          <YAxis
            // Left-aligned at the chart's left edge so the numbers line up
            // with the "Hosts" axis title above them.
            tick={(props: any) => (
              <text x={0} y={props.y} dy={4} textAnchor="start" fontSize={12}>
                {formatYAxis(props.payload.value)}
              </text>
            )}
            width={40}
            allowDecimals={false}
            domain={[0, "auto"]}
            tickLine={false}
            axisLine={false}
          />
          <Tooltip
            content={renderTooltip}
            cursor={{
              stroke: "var(--ui-fleet-black-50)",
              strokeDasharray: "3 3",
            }}
            isAnimationActive={false}
          />
          {/* recharts' left-to-right draw is replaced by a CSS fade (see _styles.scss). */}
          <Area
            isAnimationActive={false}
            type="linear"
            dataKey="value"
            stroke={LINE_COLOR}
            strokeWidth={2}
            fill={LINE_COLOR}
            fillOpacity={0.08}
            connectNulls
            dot={hasGaps ? { r: 3, fill: LINE_COLOR, strokeWidth: 0 } : false}
            activeDot={{
              r: 5,
              fill: "var(--core-fleet-white)",
              stroke: LINE_COLOR,
              strokeWidth: 2,
            }}
          />
        </AreaChart>
      </ResponsiveContainer>
    </div>
  );
};

export default LineChartViz;
