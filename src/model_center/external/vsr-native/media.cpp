#include "media.h"

#include <windows.h>

#include <algorithm>
#include <cmath>
#include <regex>
#include <stdexcept>

#include "job.h"

namespace vsr {
namespace {

struct Pipe {
    HANDLE read = nullptr;
    HANDLE write = nullptr;
};

struct Child {
    HANDLE process = nullptr;
    DWORD pid = 0;
};

std::wstring quote(const std::filesystem::path& value) {
    return L"\"" + value.native() + L"\"";
}

void close_handles(Pipe& pipe) {
    if (pipe.read) { CloseHandle(pipe.read); pipe.read = nullptr; }
    if (pipe.write) { CloseHandle(pipe.write); pipe.write = nullptr; }
}

Child spawn(std::wstring command, Pipe* stdin_pipe, Pipe* stdout_pipe) {
    HANDLE stdin_read = nullptr, stdout_write = nullptr;
    SECURITY_ATTRIBUTES security{};
    security.nLength = sizeof(security);
    security.bInheritHandle = TRUE;
    Pipe in{}, out{};
    if (stdin_pipe != nullptr) {
        if (!CreatePipe(&in.read, &in.write, &security, 0) ||
            !SetHandleInformation(in.write, HANDLE_FLAG_INHERIT, 0)) {
            close_handles(in);
            throw JobError("process_spawn_failed");
        }
        stdin_read = in.read;
    }
    if (stdout_pipe != nullptr) {
        if (!CreatePipe(&out.read, &out.write, &security, 0) ||
            !SetHandleInformation(out.read, HANDLE_FLAG_INHERIT, 0)) {
            close_handles(in);
            close_handles(out);
            throw JobError("process_spawn_failed");
        }
        stdout_write = out.write;
    }
    STARTUPINFOW startup{};
    startup.cb = sizeof(startup);
    startup.dwFlags = STARTF_USESTDHANDLES | STARTF_USESHOWWINDOW;
    startup.wShowWindow = SW_HIDE;
    startup.hStdInput = stdin_read != nullptr ? stdin_read : GetStdHandle(STD_INPUT_HANDLE);
    startup.hStdOutput = stdout_write != nullptr ? stdout_write : GetStdHandle(STD_OUTPUT_HANDLE);
    startup.hStdError = GetStdHandle(STD_ERROR_HANDLE);
    PROCESS_INFORMATION info{};
    BOOL ok = CreateProcessW(nullptr, command.data(), nullptr, nullptr, TRUE,
                             CREATE_NO_WINDOW, nullptr, nullptr, &startup, &info);
    DWORD error = GetLastError();
    if (in.read) CloseHandle(in.read);
    if (out.write) CloseHandle(out.write);
    if (!ok) {
        close_handles(in);
        close_handles(out);
        (void)error;
        throw JobError("process_spawn_failed");
    }
    CloseHandle(info.hThread);
    if (stdin_pipe != nullptr) *stdin_pipe = in;
    if (stdout_pipe != nullptr) *stdout_pipe = out;
    Child child;
    child.process = info.hProcess;
    child.pid = info.dwProcessId;
    return child;
}

void reap(Child& child, bool terminate) {
    if (child.process == nullptr) return;
    if (terminate && WaitForSingleObject(child.process, 0) == WAIT_TIMEOUT) {
        TerminateProcess(child.process, 1);
    }
    WaitForSingleObject(child.process, 30000);
    CloseHandle(child.process);
    child.process = nullptr;
}

void require_exit(Child& child, const char* code) {
    if (child.process == nullptr) return;
    WaitForSingleObject(child.process, INFINITE);
    DWORD status = 1;
    GetExitCodeProcess(child.process, &status);
    CloseHandle(child.process);
    child.process = nullptr;
    if (status != 0) throw JobError(code);
}

void write_all(HANDLE handle, const uint8_t* data, size_t size) {
    size_t offset = 0;
    while (offset < size) {
        DWORD written = 0;
        if (!WriteFile(handle, data + offset, static_cast<DWORD>(std::min<size_t>(size - offset, 1 << 20)), &written, nullptr) || written == 0) {
            throw JobError("encode_failed");
        }
        offset += written;
    }
}

std::string read_all(HANDLE handle) {
    std::string data;
    char buffer[4096];
    for (;;) {
        DWORD got = 0;
        if (!ReadFile(handle, buffer, sizeof(buffer), &got, nullptr) || got == 0) break;
        data.append(buffer, got);
    }
    return data;
}

} // namespace

MediaInfo probe_media(const std::filesystem::path& ffmpeg, const std::filesystem::path& input) {
    std::wstring command = quote(ffmpeg) + L" -hide_banner -nostdin -i " + quote(input);
    Pipe err{};
    SECURITY_ATTRIBUTES security{};
    security.nLength = sizeof(security);
    security.bInheritHandle = TRUE;
    if (!CreatePipe(&err.read, &err.write, &security, 0) ||
        !SetHandleInformation(err.read, HANDLE_FLAG_INHERIT, 0)) {
        close_handles(err);
        throw JobError("invalid_media");
    }
    STARTUPINFOW startup{};
    startup.cb = sizeof(startup);
    startup.dwFlags = STARTF_USESTDHANDLES | STARTF_USESHOWWINDOW;
    startup.wShowWindow = SW_HIDE;
    startup.hStdInput = GetStdHandle(STD_INPUT_HANDLE);
    startup.hStdOutput = err.write;
    startup.hStdError = err.write;
    PROCESS_INFORMATION info{};
    std::wstring mutable_command = command;
    BOOL ok = CreateProcessW(nullptr, mutable_command.data(), nullptr, nullptr, TRUE,
                             CREATE_NO_WINDOW, nullptr, nullptr, &startup, &info);
    CloseHandle(err.write);
    if (!ok) {
        CloseHandle(err.read);
        throw JobError("invalid_media");
    }
    std::string log = read_all(err.read);
    CloseHandle(err.read);
    WaitForSingleObject(info.hProcess, INFINITE);
    CloseHandle(info.hProcess);
    CloseHandle(info.hThread);
    if (log.size() > 1 << 20) throw JobError("invalid_media");
    MediaInfo media;
    std::smatch match;
    static const std::regex video(R"(Video:[^\n]*)");
    std::string video_line;
    if (std::regex_search(log, match, video)) video_line = match.str();
    if (video_line.empty()) throw JobError("invalid_media");
    static const std::regex size(R"(,\s*(\d{2,5})x(\d{2,5})[\s,])");
    if (!std::regex_search(video_line, match, size)) throw JobError("invalid_media");
    media.width = std::stoi(match[1].str());
    media.height = std::stoi(match[2].str());
    static const std::regex fps(R"((\d+(?:\.\d+)?)\s+fps)");
    if (!std::regex_search(video_line, match, fps)) throw JobError("invalid_media");
    media.fps_expression = match[1].str();
    media.fps = std::stod(media.fps_expression);
    static const std::regex duration(R"(Duration:\s*(\d+):(\d+):(\d+(?:\.\d+)?))");
    if (std::regex_search(log, match, duration)) {
        double seconds = std::stod(match[1].str()) * 3600 + std::stod(match[2].str()) * 60 + std::stod(match[3].str());
        media.frame_count = static_cast<int64_t>(std::llround(seconds * media.fps));
    }
    if (media.width <= 0 || media.height <= 0 || !(media.fps > 0.0) || media.frame_count <= 0) {
        throw JobError("invalid_media");
    }
    media.has_audio = log.find("Audio:") != std::string::npos;
    return media;
}

struct FrameReader::Impl {
    Child child;
    Pipe out;
    size_t frame_bytes = 0;
    std::vector<uint8_t> pending;
    size_t pending_offset = 0;
    ~Impl() {
        close_handles(out);
        reap(child, true);
    }
};

FrameReader::FrameReader(const std::filesystem::path& ffmpeg, const std::filesystem::path& input, const MediaInfo& info) {
    impl_ = new Impl();
    impl_->frame_bytes = static_cast<size_t>(info.width) * info.height * 3;
    std::wstring command = quote(ffmpeg) + L" -hide_banner -nostdin -loglevel error -i " + quote(input) +
        L" -map 0:v:0 -an -sn -dn -f rawvideo -pix_fmt bgr24 -";
    try {
        impl_->child = spawn(std::move(command), nullptr, &impl_->out);
        if (impl_->out.write) { CloseHandle(impl_->out.write); impl_->out.write = nullptr; }
    } catch (...) {
        delete impl_;
        impl_ = nullptr;
        throw;
    }
}

FrameReader::~FrameReader() {
    delete impl_;
}

bool FrameReader::read(std::vector<uint8_t>& frame) {
    frame.resize(impl_->frame_bytes);
    size_t filled = 0;
    if (impl_->pending_offset < impl_->pending.size()) {
        size_t available = impl_->pending.size() - impl_->pending_offset;
        size_t take = std::min(available, impl_->frame_bytes);
        std::copy_n(impl_->pending.data() + impl_->pending_offset, take, frame.data());
        impl_->pending_offset += take;
        filled = take;
    }
    while (filled < impl_->frame_bytes) {
        DWORD got = 0;
        BOOL ok = ReadFile(impl_->out.read, frame.data() + filled,
                           static_cast<DWORD>(std::min<size_t>(impl_->frame_bytes - filled, 1 << 20)), &got, nullptr);
        if (!ok || got == 0) {
            if (filled == 0) {
                require_exit(impl_->child, "decode_failed");
                return false;
            }
            throw JobError("decode_failed");
        }
        filled += got;
    }
    ++frames_read_;
    return true;
}

struct FrameWriter::Impl {
    Child child;
    Pipe in;
    ~Impl() {
        close_handles(in);
        reap(child, true);
    }
};

FrameWriter::FrameWriter(const std::filesystem::path& ffmpeg, const std::filesystem::path& output, const MediaInfo& info) {
    impl_ = new Impl();
    std::wstring command = quote(ffmpeg) + L" -y -hide_banner -loglevel error -f rawvideo -pix_fmt bgr24 -s " +
        std::to_wstring(info.width) + L"x" + std::to_wstring(info.height) + L" -r " +
        std::wstring(info.fps_expression.begin(), info.fps_expression.end()) +
        L" -i - -an -c:v libx264 -pix_fmt yuv420p -crf 18 -preset fast " + quote(output);
    try {
        impl_->child = spawn(std::move(command), &impl_->in, nullptr);
        if (impl_->in.read) { CloseHandle(impl_->in.read); impl_->in.read = nullptr; }
    } catch (...) {
        delete impl_;
        impl_ = nullptr;
        throw;
    }
}

FrameWriter::~FrameWriter() {
    delete impl_;
}

void FrameWriter::write(const std::vector<uint8_t>& frame) {
    if (finished_) throw JobError("encode_failed");
    write_all(impl_->in.write, frame.data(), frame.size());
}

void FrameWriter::finish() {
    if (finished_) return;
    finished_ = true;
    close_handles(impl_->in);
    require_exit(impl_->child, "encode_failed");
}

void merge_audio(const std::filesystem::path& ffmpeg, const std::filesystem::path& input,
                 const std::filesystem::path& silent_video, const std::filesystem::path& output) {
    std::wstring command = quote(ffmpeg) + L" -y -hide_banner -nostdin -loglevel error -i " + quote(silent_video) +
        L" -i " + quote(input) + L" -map 0:v:0 -map 1:a? -c copy -movflags +faststart " + quote(output);
    Child child = spawn(std::move(command), nullptr, nullptr);
    require_exit(child, "audio_merge_failed");
}

} // namespace vsr
