import React from "react";

export const renderAppleManualEnrollmentDisabled = (
  type: string,
  isGlobalAdmin?: boolean
) => {
  return (
    <div className="platform-wrapper__apple-manual-enrollment-disabled">
      <p>Only {type} hosts in Apple Business can enroll.</p>
      <p>
        {isGlobalAdmin ? (
          <>
            To allow manual enrollment, turn off the{" "}
            <b>Allow only Apple Business enrollments</b> setting in{" "}
            <b>Organization settings &gt; Advanced options</b>.
          </>
        ) : (
          "Contact your administrator to allow manual enrollment."
        )}
      </p>
    </div>
  );
};

export const renderAndroidManualEnrollmentDisabled = (
  isGlobalAdmin?: boolean
) => {
  return (
    <div className="platform-wrapper__apple-manual-enrollment-disabled">
      <p>Android hosts can only enroll with zero-touch enrollment.</p>
      <p>
        {isGlobalAdmin ? (
          <>
            To allow manual enrollment, turn off the{" "}
            <b>Allow only Android zero-touch enrollments</b> setting in{" "}
            <b>Organization settings &gt; Advanced options</b>.
          </>
        ) : (
          "Contact your administrator to allow manual enrollment."
        )}
      </p>
    </div>
  );
};
