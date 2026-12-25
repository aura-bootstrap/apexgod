// Independent full-audio batch entry; reuse the production UTF-8/timeline reducer.
#pragma push_macro("main")
#undef main
#define main apexgod_stream_entry_not_called
#include "../stream/main.cpp"
#pragma pop_macro("main")
#include <filesystem>
#include <fstream>
#include <sstream>

static constexpr size_t batch_limit = 4u << 20;
static constexpr uint64_t wav_limit = 1ull << 30;
#ifdef WHISPER_BATCH_VULKAN
static constexpr const char * batch_version = "4979e04-batch-v4-vulkan";
#else
static constexpr const char * batch_version = "4979e04-batch-v3";
#endif
struct BatchArgs { std::string model, wav, output; bool vad; std::string vad_model; int threads; bool cue_mode; bool vad_sentence; int max_len; bool split_on_word; };
static BatchArgs batch_args(int argc, char ** argv) {
    // -t is optional: when omitted, decoder_threads selects for the active backend.
    const bool have_t = argc == 17 || argc == 20;
    require(have_t || argc == 15 || argc == 18, "arguments");
    const int shift = have_t ? 0 : 2;
    for (auto pair : {std::pair<int,const char *>{1,"-m"},{3,"-f"},{5,"-l"},{6,"zh"}}) {
        require(std::string(argv[pair.first]) == pair.second, "arguments");
    }
    for (auto pair : {std::pair<int,const char *>{9,"-ml"},{11,"-sow"},{12,"-ojf"},{13,"-of"},{15,"-np"},{16,"-ng"}}) {
        require(std::string(argv[pair.first-shift]) == pair.second, "arguments");
    }
    const std::string ml_mode(argv[10-shift]);
    require(ml_mode == "1" || ml_mode == "60" || ml_mode == "0", "arguments");
    const bool cue_mode = ml_mode == "60";
    const bool vad_sentence = ml_mode == "0";
    int threads = 0;
    if (have_t) {
        require(std::string(argv[7]) == "-t", "arguments");
        const std::string value = argv[8];
        require(!value.empty() && value.size() <= 3 && value.find_first_not_of("0123456789") == std::string::npos, "arguments");
        threads = std::stoi(value);
        require(threads >= 1 && threads <= 256, "arguments");
    }
    require(argv[2][0] && argv[4][0] && argv[14-shift][0], "arguments");
    const bool vad = argc == (have_t ? 20 : 18);
    if (vad) require(std::string(argv[17-shift]) == "--vad" && std::string(argv[18-shift]) == "--vad-model" && argv[19-shift][0] && std::string(argv[19-shift]).rfind("-",0) != 0, "arguments");
    if (cue_mode) require(!vad, "arguments");
    if (vad_sentence) require(vad, "arguments");
    return {argv[2],argv[4],argv[14-shift],vad,vad ? argv[19-shift] : "",threads,cue_mode,vad_sentence,vad_sentence?0:(cue_mode?60:1),ml_mode=="1"};
}
static uint32_t le(const unsigned char * p, int n) {
    uint32_t v=0; for (int i=0;i<n;++i) v |= static_cast<uint32_t>(p[i]) << (8*i); return v;
}
static void exact(std::istream & in, unsigned char * p, size_t n) {
    require(static_cast<bool>(in.read(reinterpret_cast<char *>(p), static_cast<std::streamsize>(n))), "wav_invalid");
}
static std::vector<float> read_wav(std::istream & in, uint64_t size) {
    require(size >= 44 && size <= wav_limit, "wav_size");
    unsigned char h[16]; exact(in,h,12);
    require(std::string(reinterpret_cast<char *>(h),4)=="RIFF" && std::string(reinterpret_cast<char *>(h+8),4)=="WAVE" && le(h+4,4)+8ull==size, "wav_invalid");
    uint64_t pos=12; bool fmt=false, data=false; std::vector<float> samples;
    while (pos<size) {
        require(size-pos>=8,"wav_invalid"); exact(in,h,8); pos+=8;
        std::string tag(reinterpret_cast<char *>(h),4); uint64_t n=le(h+4,4), padded=n+(n&1);
        require(padded<=size-pos,"wav_invalid");
        if (tag=="fmt ") {
            require(!fmt && !data && n==16,"wav_format"); exact(in,h,16);
            require(le(h,2)==1 && le(h+2,2)==1 && le(h+4,4)==16000 && le(h+8,4)==32000 && le(h+12,2)==2 && le(h+14,2)==16,"wav_format"); fmt=true;
        } else if (tag=="data") {
            require(fmt && !data && n>0 && n%2==0 && n/2<=7200ull*rate,"wav_duration"); data=true;
            samples.resize(static_cast<size_t>(n/2)); unsigned char block[8192]; size_t offset=0;
            while (offset<samples.size()) {
                size_t count=std::min(samples.size()-offset,sizeof(block)/2); exact(in,block,count*2);
                for(size_t i=0;i<count;++i) samples[offset+i]=static_cast<int16_t>(le(block+2*i,2))/32768.f;
                offset+=count;
            }
        } else { in.seekg(static_cast<std::streamoff>(n),std::ios::cur); require(static_cast<bool>(in),"wav_invalid"); }
        if(n&1) { unsigned char pad; exact(in,&pad,1); }
        pos+=padded;
    }
    require(fmt && data && in.peek()==EOF,"wav_invalid"); return samples;
}
static int64_t milliseconds(const J & time) { return static_cast<int64_t>(std::llround(time.get<double>()*1000)); }
static void batch_segment(J & document, const J & segment, size_t & budget) {
    J tokens=J::array(); std::string text;
    for(const auto & w:segment["words"]) {
        auto piece=w["text"].get<std::string>(); auto trimmed=compact(piece);
        // These strings are control tokens to the fixed adapter, not lexical output.
        require(!trimmed.empty() && !(trimmed.rfind("<|",0)==0 && trimmed.size()>=4 && trimmed.substr(trimmed.size()-2)=="|>") && !(trimmed.rfind("[_",0)==0 && trimmed.back()==']'),"token_invalid");
        auto from=milliseconds(w["start_sec"]), to=milliseconds(w["end_sec"]); require(from<to,"token_timeline");
        require(piece.size()<=batch_limit && budget<=batch_limit-piece.size(),"output_limit"); budget+=piece.size();
        require(budget<=batch_limit-160,"output_limit"); budget+=160;
        tokens.push_back({{"text",piece},{"offsets",{{"from",from},{"to",to}}}}); text+=piece;
    }
    require(!tokens.empty(),"result_empty");
    document["transcription"].push_back({{"text",text},{"offsets",{{"from",tokens.front()["offsets"]["from"]},{"to",tokens.back()["offsets"]["to"]}}},{"tokens",tokens}});
}
static void batch_token(TokenAccumulator & tokens, const std::string & piece, int64_t t0, int64_t t1) {
    auto trimmed=compact(piece);
    if((trimmed.rfind("<|",0)==0 && trimmed.size()>=4 && trimmed.substr(trimmed.size()-2)=="|>") || (trimmed.rfind("[_",0)==0 && trimmed.back()==']')) return;
    tokens.add(piece,t0,t1);
    require(tokens.text.size()+tokens.pending.size()+tokens.fragment.size()<=batch_limit && tokens.words.size()<=batch_limit/160,"output_limit");
}
static void batch_finish(J & doc, TokenAccumulator & tokens, size_t & budget) {
    J reduced=J::array(); tokens.finish(reduced);
    // Complete lexical groups may cross upstream segment boundaries, not VAD ranges.
    for(const auto & item:reduced) for(const auto & word:item["words"]) {
        J group={{"words",J::array({word})}}; batch_segment(doc,group,budget);
    }
}
struct BoundedJSON : std::streambuf {
    std::string bytes;
    int_type overflow(int_type c) override {
        if(traits_type::eq_int_type(c,traits_type::eof())) return traits_type::not_eof(c);
        require(bytes.size()<batch_limit,"output_limit"); bytes.push_back(traits_type::to_char_type(c)); return c;
    }
    std::streamsize xsputn(const char * s,std::streamsize n) override {
        require(n>=0 && static_cast<size_t>(n)<=batch_limit-bytes.size(),"output_limit"); bytes.append(s,static_cast<size_t>(n)); return n;
    }
};
static std::string batch_json(const J & doc) {
    require(!doc["transcription"].empty(),"result_empty"); BoundedJSON buffer; std::ostream out(&buffer); out.exceptions(std::ios::badbit|std::ios::failbit); out<<doc; return buffer.bytes;
}
static void batch_write(const std::string & name,const std::string & bytes) {
#ifdef _WIN32
    auto path=std::filesystem::u8path(name).wstring();
    HANDLE f=CreateFileW(path.c_str(),GENERIC_WRITE,0,nullptr,CREATE_NEW,FILE_ATTRIBUTE_NORMAL|FILE_FLAG_OPEN_REPARSE_POINT,nullptr);
    require(f!=INVALID_HANDLE_VALUE,"output_open"); DWORD written=0;
    bool ok=WriteFile(f,bytes.data(),static_cast<DWORD>(bytes.size()),&written,nullptr)!=0 && written==bytes.size();
    bool closed=CloseHandle(f)!=0; require(ok && closed,"output_write");
#else
    (void)name; (void)bytes; throw Failure("platform_unsupported");
#endif
}
static J batch_info() {
    J info={{"schema",1},{"component_id","whisper-batch"},{"version",batch_version},{"os","windows"},{"arch","amd64"},{"native",true},{"packaging","native"},{"protocol","apexgod.whispercpp.batch/v1"},{"protocols",J::array({"apexgod.whispercpp.batch/v1"})},{"source_commit","4979e04f5dcaccb36057e059bbaed8a2f5288315"},{"vad_supported",true},{"inference","not_tested"}};
#ifdef WHISPER_BATCH_VULKAN
    info["gpu_backend"]="vulkan";
#endif
    return info;
}
int main(int argc,char ** argv) {
#ifdef _WIN32
    SetErrorMode(SEM_FAILCRITICALERRORS|SEM_NOGPFAULTERRORBOX);
#endif
    whisper_log_set(quiet,nullptr);
    try {
        NativeArguments native_arguments(argc,argv);
        argc = native_arguments.argc();
        argv = native_arguments.argv();
        if(argc==2 && std::string(argv[1])=="--component-info") { std::cout<<batch_info().dump()<<'\n'; return 0; }
        auto args=batch_args(argc,argv);
        std::ifstream in(std::filesystem::u8path(args.wav),std::ios::binary|std::ios::ate); require(static_cast<bool>(in),"wav_open");
        auto size=in.tellg(); require(size>=0,"wav_size"); in.seekg(0); auto audio=read_wav(in,static_cast<uint64_t>(size)); in.close();
        // Prefer the GPU backend. A missing or unusable Vulkan device must not
        // fail the request, so fall back to CPU with the same parameters.
        auto cp=whisper_context_default_params(); cp.use_gpu=true;
        std::unique_ptr<whisper_context,decltype(&whisper_free)> ctx(whisper_init_from_file_with_params(args.model.c_str(),cp),whisper_free);
        bool gpu=true;
        if(!ctx) {
            gpu=false;
            cp.use_gpu=false;
            ctx.reset(whisper_init_from_file_with_params(args.model.c_str(),cp));
        }
        require(ctx!=nullptr,"model_load");
        args.threads=decoder_threads(args.threads,gpu);
        auto p=whisper_full_default_params(WHISPER_SAMPLING_GREEDY); p.n_threads=args.threads; p.language="zh";
        p.print_special=p.print_progress=p.print_realtime=p.print_timestamps=false;
        p.token_timestamps=true; p.max_len=args.max_len; p.split_on_word=args.split_on_word; p.vad=false;
        std::unique_ptr<whisper_vad_context,decltype(&whisper_vad_free)> vad(nullptr,whisper_vad_free);
        std::unique_ptr<whisper_state,decltype(&whisper_free_state)> state(nullptr,whisper_free_state);
        std::vector<VADRange> ranges;
        if(args.vad && !args.vad_sentence) {
            auto vp=whisper_vad_default_context_params(); vp.use_gpu=false; vp.n_threads=args.threads;
            vad.reset(whisper_vad_init_from_file_with_params(args.vad_model.c_str(),vp)); require(vad!=nullptr,"vad_model_load");
            std::unique_ptr<whisper_vad_segments,decltype(&whisper_vad_free_segments)> segments(
                whisper_vad_segments_from_samples(vad.get(),whisper_vad_default_params(),audio.data(),static_cast<int>(audio.size())),whisper_vad_free_segments);
            require(segments!=nullptr,"vad_failed"); int64_t end=0;
            for(int i=0;i<whisper_vad_segments_n_segments(segments.get());++i) {
                auto range=vad_range(whisper_vad_segments_get_segment_t0(segments.get(),i),whisper_vad_segments_get_segment_t1(segments.get(),i),audio.size(),end);
                if(range.end>range.start) ranges.push_back(range);
                end=range.end;
            }
            require(!ranges.empty(),"result_empty");
            state.reset(whisper_init_state(ctx.get())); require(state!=nullptr,"state_init");
            p.no_context=true;
        } else if (!args.vad_sentence) ranges.push_back({0,static_cast<int64_t>(audio.size())});
        J doc={{"transcription",J::array()}}; double candidate_end=0; size_t budget=32;
        if(args.vad_sentence) {
            auto vp=whisper_vad_default_context_params(); vp.use_gpu=false; vp.n_threads=args.threads;
            std::unique_ptr<whisper_vad_context,decltype(&whisper_vad_free)> svad(whisper_vad_init_from_file_with_params(args.vad_model.c_str(),vp),whisper_vad_free);
            require(svad!=nullptr,"vad_model_load");
            auto vpar=whisper_vad_default_params();
            vpar.threshold=0.35f;
            vpar.min_speech_duration_ms=120;
            vpar.min_silence_duration_ms=200;
            vpar.max_speech_duration_s=30.0f;
            vpar.speech_pad_ms=0;
            vpar.samples_overlap=0.0f;
            std::unique_ptr<whisper_vad_segments,decltype(&whisper_vad_free_segments)> vsegs(
                whisper_vad_segments_from_samples(svad.get(),vpar,audio.data(),static_cast<int>(audio.size())),whisper_vad_free_segments);
            require(vsegs!=nullptr,"vad_failed");
            std::vector<VADRange> vrs; int64_t vend=0;
            for(int i=0;i<whisper_vad_segments_n_segments(vsegs.get());++i) {
                auto r=vad_range(whisper_vad_segments_get_segment_t0(vsegs.get(),i),whisper_vad_segments_get_segment_t1(vsegs.get(),i),static_cast<int64_t>(audio.size()),vend);
                if(r.end>r.start) { vrs.push_back(r); vend=r.end; }
            }
            std::vector<VADRange> chunks;
            for(const auto & r : vrs) {
                if(!chunks.empty() && (r.start-chunks.back().end) < 900LL*rate/1000 && (r.end-chunks.back().start) <= 20LL*rate) {
                    chunks.back().end=r.end;
                } else chunks.push_back(r);
            }
            std::vector<VADRange> pchunks;
            for(size_t i=0;i<chunks.size();++i) {
                int64_t s=chunks[i].start, e=chunks[i].end;
                int64_t left_lim=i==0 ? 0 : chunks[i-1].end;
                int64_t right_lim=i+1==chunks.size() ? static_cast<int64_t>(audio.size()) : chunks[i+1].start;
                int64_t pad_s=std::min(static_cast<int64_t>(120*rate/1000),(s-left_lim)/2);
                int64_t pad_e=std::min(static_cast<int64_t>(120*rate/1000),(right_lim-e)/2);
                pchunks.push_back({s-pad_s,e+pad_e});
            }
            p.vad=false; p.no_context=true; p.max_len=0; p.split_on_word=false; p.token_timestamps=false;
            struct CoarseSeg { std::string text; int64_t wf, wt; };
            int64_t prev_to_ms=0, dur_ms=(int64_t)(audio.size()*1000/rate);
            for(const auto & c : pchunks) {
                if(c.end<=c.start) continue;
                int vrc=whisper_full(ctx.get(),p,audio.data()+c.start,static_cast<int>(c.end-c.start));
                require(vrc==0,"decode_failed");
                int vcount=whisper_full_n_segments(ctx.get());
                std::vector<CoarseSeg> cs;
                for(int s=0;s<vcount;++s) {
                    std::string text=whisper_full_get_segment_text(ctx.get(),s);
                    auto trim=compact(text);
                    if(trim.empty() || (trim.rfind("<|",0)==0 && trim.size()>=4 && trim.substr(trim.size()-2)=="|>") || (trim.rfind("[_",0)==0 && (int)trim.back()==93)) continue;
                    int64_t wf=std::max(c.start,std::min(c.end,c.start+static_cast<int64_t>(whisper_full_get_segment_t0(ctx.get(),s))*rate/100));
                    int64_t wt=std::max(c.start,std::min(c.end,c.start+static_cast<int64_t>(whisper_full_get_segment_t1(ctx.get(),s))*rate/100));
                    if(wt<wf) wt=wf;
                    cs.push_back({text,wf,wt});
                }
                int64_t prev_e=c.start;
                const size_t K=cs.size();
                for(size_t k=0;k<K;++k) {
                    int64_t wf=std::max(prev_e,cs[k].wf), wt=std::max(wf,cs[k].wt);
                    int vf=-1, vl=-1;
                    for(int j=0;j<static_cast<int>(vrs.size());++j) {
                        if(vrs[j].end<=wf) continue;
                        if(vrs[j].start>=wt && vl>=0) break;
                        if(vrs[j].end>wf && vrs[j].start<wt) { if(vf<0) vf=j; vl=j; }
                    }
                    int64_t f=cs[k].wf, e=cs[k].wt;
                    if(vf>=0) {
                        f=vrs[vf].start;
                        e=vrs[vl].end;
                        if(k+1<K) {
                            int64_t nwf=cs[k+1].wf, nwt=std::max(nwf,cs[k+1].wt);
                            if(nwf<vrs[vl].end && nwt>vrs[vl].start) {
                                int64_t mid=std::max(wf,std::min(vrs[vl].end-rate*20/1000,nwf));
                                if(mid>f+rate*40/1000) e=std::min(e,mid);
                            }
                        }
                    }
                    f=std::max(f,prev_e);
                    e=std::max(e,f+rate/100);
                    prev_e=e;
                    int64_t f0=std::max(prev_to_ms,static_cast<int64_t>(f*1000/rate));
                    int64_t t1=std::min(static_cast<int64_t>(e*1000/rate),dur_ms);
                    if(t1-f0<120) continue;
                    prev_to_ms=t1;
                    budget+=cs[k].text.size()+160;
                    require(budget<=batch_limit/2,"output_limit");
                    J one_tok=J::array({{{"text",cs[k].text},{"offsets",{{"from",f0},{"to",t1}}}}});
                    doc["transcription"].push_back({{"text",cs[k].text},{"offsets",{{"from",f0},{"to",t1}}},{"tokens",one_tok}});
                }
            }
            batch_write(args.output+".json",batch_json(doc)); return 0;
        }
        for(auto range:ranges) {
            int decoded=args.vad ? whisper_full_with_state(ctx.get(),state.get(),p,audio.data()+range.start,static_cast<int>(range.end-range.start))
                                 : whisper_full(ctx.get(),p,audio.data(),static_cast<int>(audio.size()));
            require(decoded==0,"decode_failed");
            int count=args.vad ? whisper_full_n_segments_from_state(state.get()) : whisper_full_n_segments(ctx.get());
            if (args.cue_mode) {
                std::vector<std::string> cue_text(count);
                std::vector<int64_t> cue_from(count,-1), cue_to(count,-1);
                std::string frag; int64_t frag_f=-1, frag_to=-1; int cur_s=0;
                for(int s=0;s<count;++s) {
                    int n=whisper_full_n_tokens(ctx.get(),s);
                    for(int t=0;t<n;++t) {
                        auto td=whisper_full_get_token_data(ctx.get(),s,t);
                        if(td.id>=whisper_token_eot(ctx.get())) continue;
                        const std::string piece=whisper_full_get_token_text(ctx.get(),s,t);
                        if(piece.empty()) continue;
                        int64_t f=(int64_t)std::llround(td.t0*10.0), to=(int64_t)std::llround(td.t1*10.0);
                        if(to<=f) to=f+10;
                        if(frag.empty()) { frag_f=f; frag_to=to; cur_s=s; } else { frag_to=std::max(frag_to,to); }
                        frag+=piece;
                        auto st=utf8_status(frag);
                        if(st==UTF8::invalid) { frag.clear(); continue; }
                        if(st==UTF8::incomplete) continue;
                        std::string group=frag; frag.clear();
                        auto trim=compact(group);
                        if(trim.empty() || (trim.rfind("<|",0)==0 && trim.size()>=4 && trim.substr(trim.size()-2)=="|>") || (trim.rfind("[_",0)==0 && (int)trim.back()==93)) continue;
                        cue_text[cur_s]+=group;
                        if(cue_from[cur_s]<0) cue_from[cur_s]=frag_f;
                        cue_to[cur_s]=frag_to;
                        budget+=group.size()+160;
                        require(budget<=batch_limit/2,"output_limit");
                    }
                }
                int64_t prev_to=0, dur_ms=(int64_t)(audio.size()*1000/rate);
                for(int s=0;s<count;++s) {
                    if(cue_from[s]<0 || compact(cue_text[s]).empty()) continue;
                    int64_t f0=std::max(prev_to,cue_from[s]);
                    int64_t t0=std::max(f0+10,cue_to[s]);
                    t0=std::min(t0,dur_ms);
                    if(f0>=t0) continue;
                    prev_to=t0;
                    J one_tok=J::array({{{"text",cue_text[s]},{"offsets",{{"from",f0},{"to",t0}}}}});
                    doc["transcription"].push_back({{"text",cue_text[s]},{"offsets",{{"from",f0},{"to",t0}}},{"tokens",one_tok}});
                }
            } else {
            TokenAccumulator tokens{J::array(),"","",-1,-1,args.vad,range,0,static_cast<int64_t>(audio.size()),0,candidate_end};
            int count=args.vad ? whisper_full_n_segments_from_state(state.get()) : whisper_full_n_segments(ctx.get());
            for(int s=0;s<count;++s) {
                int n=args.vad ? whisper_full_n_tokens_from_state(state.get(),s) : whisper_full_n_tokens(ctx.get(),s);
                for(int t=0;t<n;++t) {
                    auto td=args.vad ? whisper_full_get_token_data_from_state(state.get(),s,t) : whisper_full_get_token_data(ctx.get(),s,t);
                    if(td.id>=whisper_token_eot(ctx.get())) continue;
                    auto piece=args.vad ? whisper_full_get_token_text_from_state(ctx.get(),state.get(),s,t) : whisper_full_get_token_text(ctx.get(),s,t);
                    batch_token(tokens,piece,td.t0,td.t1);
                }
            }
            batch_finish(doc,tokens,budget);
            }
        }
        batch_write(args.output+".json",batch_json(doc)); return 0;
    } catch(const Failure & e) { std::fprintf(stderr,"%s\n",e.what()); }
      catch(const std::exception & e) { std::fprintf(stderr,"batch_std_exception:%s\n",e.what()); }
      catch(...) { std::fputs("batch_failed\n",stderr); }
    return 1;
}
