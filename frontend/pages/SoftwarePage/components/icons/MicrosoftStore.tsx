import { uniqueId } from "lodash";
import React from "react";
import type { SVGProps } from "react";

const MicrosoftStore = (props: SVGProps<SVGSVGElement>) => {
  const bodyFillId = uniqueId("body-fill-");
  const handleFillId = uniqueId("handle-fill-");
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      fill="none"
      viewBox="0 0 32 32"
      {...props}
    >
      <g transform="scale(1.3333)">
        <path
          stroke={`url(#${handleFillId})`}
          strokeLinecap="round"
          strokeWidth="1.5"
          d="M6 3.75V1.5c0-.414.336-.75.75-.75h9.75c.414 0 .75.336.75.75v2.25"
        />
        <path
          fill={`url(#${bodyFillId})`}
          d="M.375 4c0-.552.448-1 1-1h21.25c.552 0 1 .448 1 1v15.125A4.125 4.125 0 0 1 19.5 23.25h-15A4.125 4.125 0 0 1 .375 19.125z"
        />
        <path fill="#f25022" d="M6.75 8.25h4.5v4.5h-4.5z" />
        <path fill="#7fba00" d="M12 8.25h4.5v4.5H12z" />
        <path fill="#00a4ef" d="M6.75 13.5h4.5V18h-4.5z" />
        <path fill="#ffb900" d="M12 13.5h4.5V18H12z" />
      </g>
      <defs>
        <linearGradient
          id={bodyFillId}
          x1="12"
          x2="16.5"
          y1="3"
          y2="24"
          gradientUnits="userSpaceOnUse"
        >
          <stop stopColor="#0078d4" />
          <stop offset="1" stopColor="#114a8b" />
        </linearGradient>
        <linearGradient
          id={handleFillId}
          x1="12"
          x2="12.2"
          y1=".75"
          y2="4"
          gradientUnits="userSpaceOnUse"
        >
          <stop stopColor="#30daff" />
          <stop offset="1" stopColor="#0094d4" />
        </linearGradient>
      </defs>
    </svg>
  );
};

export default MicrosoftStore;
