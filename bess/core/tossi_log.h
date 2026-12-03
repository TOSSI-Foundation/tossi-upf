// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// tossi_log.h: bessd's log lines in the TossiCore form (tossi_log.cc). main.cc
// hands FormatPrefix to glog:
//   google::InitGoogleLogging(argv[0], &tossi::FormatPrefix, nullptr);

#ifndef BESS_TOSSI_LOG_H_
#define BESS_TOSSI_LOG_H_

#include <glog/logging.h>

#include <cstddef>
#include <ostream>
#include <sstream>
#include <string>

namespace tossi {

std::string LevelText(std::string severity);
std::string Pad(std::string text, std::size_t width);
std::string ZeroPad(int n, std::size_t width);
std::string TimeText(int year, int month, int day, int hour, int minute,
                     int second, int usec);
bool ColourWanted();
void FormatPrefix(std::ostream& s, const google::LogMessageInfo& l, void* data);

// QuoteIfNeeded returns a field value as a TossiCore line writes it: in quotes
// (with \ and " escaped) when it is empty or holds a space, '=' or '"';
// otherwise unchanged.
std::string QuoteIfNeeded(const std::string& value);

inline void AppendFields(std::string&) {}

template <typename K, typename V, typename... Rest>
void AppendFields(std::string& out, const K& key, const V& value,
                  const Rest&... rest) {
  std::ostringstream text;
  text << value;
  out += (out.empty() ? "  " : " ") + std::string(key) + "=" +
         QuoteIfNeeded(text.str());
  AppendFields(out, rest...);
}

// Fields writes key, value pairs as the fields of a TossiCore line, after the
// message's two spaces:
//   LOG(INFO) << "Worker running" << tossi::Fields("worker", 0, "core", 3);
// gives "Worker running  worker=0 core=3".
template <typename... KV>
std::string Fields(const KV&... kv) {
  static_assert(sizeof...(kv) % 2 == 0, "Fields takes key, value pairs");
  std::string out;
  AppendFields(out, kv...);
  return out;
}

}  // namespace tossi

#endif  // BESS_TOSSI_LOG_H_
