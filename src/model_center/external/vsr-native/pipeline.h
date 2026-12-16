#pragma once

#include "job.h"

namespace vsr {

// Runs the full remove pipeline and writes the protocol progress stream to
// stdout. Throws JobError on any failure; diagnostics go to the runner log.
void execute(const Job& job);

} // namespace vsr
