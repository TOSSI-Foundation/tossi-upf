// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// tossi_log.cc: bessd's log lines in the TossiCore form, the same as every
// other TossiCore NF:
//   2026-11-04 07:13:38.123  UPF    BESS      INFO   Launching BESS daemon in
//   process mode...

#include "tossi_log.h"

#include <unistd.h>

#include <cstddef>
#include <cstdlib>
#include <ostream>
#include <string>

namespace tossi {

// LevelText returns glog's level name as the 5-letter word of a TossiCore line:
// "INFO" -> "INFO ", "WARNING" -> "WARN ", "ERROR" -> "ERROR", "FATAL" ->
// "FATAL"; any other name comes back unchanged.
std::string LevelText(std::string severity) {
  if (severity == "WARNING") {
    return "WARN ";
  } else if (severity == "INFO") {
    return "INFO ";
  } else {
    return severity;
  }
}

// Pad returns text with spaces added on the right up to width characters, so
// the columns of a line stay straight: Pad("UPF", 5) is "UPF  ". Text that is
// already as wide or wider comes back unchanged (never cut).
std::string Pad(std::string text, std::size_t width) {
  while (text.size() < width) {
    text += " ";
  }
  return text;
}

// ZeroPad writes the number n with zeros in front up to width digits, for the
// time column: ZeroPad(7, 2) is "07", ZeroPad(5, 3) is "005". A number that
// already has width digits or more comes back as it is.
std::string ZeroPad(int n, std::size_t width) {
  std::string text = std::to_string(n);
  while (text.size() < width) {
    text = "0" + text;
  }
  return text;
}

// TimeText writes a moment as the first column of a TossiCore line, to the
// millisecond: TimeText(2026, 11, 4, 7, 13, 38, 123456) is "2026-11-04
// 07:13:38.123". month is 1-12 and usec is the microseconds (millionths of a
// second) inside the second.
std::string TimeText(int year, int month, int day, int hour, int minute,
                     int second, int usec) {
  return ZeroPad(year, 4) + "-" + ZeroPad(month, 2) + "-" + ZeroPad(day, 2) +
         " " + ZeroPad(hour, 2) + ":" + ZeroPad(minute, 2) + ":" +
         ZeroPad(second, 2) + "." + ZeroPad(usec / 1000, 3);
}

// The colours of a TossiCore line, the same as in every TossiCore NF: grey
// time, orange NF, the level in green (INFO), yellow (WARN) or red (ERROR,
// FATAL). The category and the message stay plain.
namespace {
const char kReset[] = "\x1b[0m";
const char kGrey[] = "\x1b[90m";
const char kOrange[] = "\x1b[38;5;208m";
const char kGreen[] = "\x1b[32m";
const char kYellow[] = "\x1b[33m";
const char kRed[] = "\x1b[31m";

// Paint returns text wrapped in colour, or text unchanged when colour is off.
std::string Paint(const std::string& text, const char* colour, bool on) {
  return on ? colour + text + kReset : text;
}

// LevelColour returns the colour of a glog level name.
const char* LevelColour(const std::string& severity) {
  if (severity == "INFO") {
    return kGreen;
  }
  if (severity == "WARNING") {
    return kYellow;
  }
  return kRed;
}
}  // namespace

// ColourWanted says whether bessd's lines get colour: TOSSI_LOG_COLOR=always or
// never decides; otherwise colour only when NO_COLOR is not set and stderr
// (where bessd writes) is a terminal. Read once, at the first line.
bool ColourWanted() {
  static const bool wanted = [] {
    const char* mode = std::getenv("TOSSI_LOG_COLOR");
    std::string m = mode ? mode : "";
    if (m == "always") {
      return true;
    }
    if (m == "never") {
      return false;
    }
    const char* no_colour = std::getenv("NO_COLOR");
    if (no_colour && *no_colour) {
      return false;
    }
    return isatty(STDERR_FILENO) == 1;
  }();
  return wanted;
}

// FormatPrefix writes the start of one bessd log line, for glog
// (InitGoogleLogging's prefix callback):
//   2026-11-04 07:13:38.123  UPF    BESS      INFO
// glog then adds one space and the message. glog's year counts from 1900 and
// its month from 0; the time is UTC when FLAGS_log_utc_time is set (main.cc
// sets it). data is not used.
void FormatPrefix(std::ostream& s, const google::LogMessageInfo& l,
                  void* data) {
  (void)data;
  bool colour = ColourWanted();
  const google::LogMessageTime& t = l.time;
  s << Paint(TimeText(t.year() + 1900, t.month() + 1, t.day(), t.hour(),
                      t.min(), t.sec(), t.usec()),
             kGrey, colour)
    << "  " << Paint(Pad("UPF", 5), kOrange, colour) << "  " << Pad("BESS", 8)
    << "  " << Paint(LevelText(l.severity), LevelColour(l.severity), colour)
    << " ";
}

std::string QuoteIfNeeded(const std::string& value) {
  if (!value.empty() && value.find_first_of(" =\"") == std::string::npos) {
    return value;
  }
  std::string out = "\"";
  for (char c : value) {
    if (c == '"' || c == '\\') {
      out += '\\';
    }
    out += c;
  }
  return out + "\"";
}

}  // namespace tossi
