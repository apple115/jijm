import re, sys
def segments(path):
    lines=open(path).read().splitlines(keepends=True)
    decls=[i for i,l in enumerate(lines) if re.match(r'^(func |type |var |const )',l)]
    segs={}
    for idx,start in enumerate(decls):
        ext=start
        while ext>0 and lines[ext-1].startswith('//'):
            ext-=1
        end=decls[idx+1] if idx+1<len(decls) else len(lines)
        # trim: next segment's extended start
        if idx+1<len(decls):
            nxt=decls[idx+1]; e2=nxt
            while e2>0 and lines[e2-1].startswith('//'): e2-=1
            end=e2
        m=re.match(r'^(?:func (?:\([^)]*\) )?|type |var |const )(\w+)',lines[start])
        name=m.group(1) if m else lines[start].strip()
        segs[name]=(ext,end,lines)
    return segs
def move(src,dst,names,out_header):
    segs=segments(src)
    lines=open(src).read().splitlines(keepends=True)
    chunks=[]; remove=[]
    for n in names:
        if n not in segs: print("MISSING",src,n); sys.exit(1)
        a,b,_=segs[n]; chunks.append("".join(lines[a:b])); remove.append((a,b))
    # remove descending
    for a,b in sorted(remove,reverse=True):
        del lines[a:b]
    open(src,'w').write("".join(lines))
    with open(dst,'a') as f:
        f.write(out_header+"\n\n"+"\n".join(chunks))
    print(f"moved {names} {src} -> {dst}")
HDR_APP="package app\n"
# workbench
move('internal/app/workbench_view.go','internal/app/workbench_data.go',['workbenchChatPreview'],HDR_APP)
# composer: no moves, aliases handled separately
# path_picker
move('internal/app/path_picker.go','internal/app/path_picker_io.go',
     ['pickerStartPath','listPathDir','listHostPathDir','openPathPicker','openHostPathPicker','localPickerHome','pathPickerSummary'],HDR_APP)
# schedule
move('internal/app/schedule_ui.go','internal/app/schedule_controller.go',
     ['scheduleCall','scheduleAction','scheduleLocalZone','edit','schedulePreview','scheduleParse'],HDR_APP)
# app.go
move('internal/app/app.go','internal/app/app_hc.go',
     ['applyConfig','startHCClient','Stop','reconcileTick','applySnapshot','applyEvent','readLines','readTerminal','finishRead','composerSendReady','launch','waitReady','isNotFound','runError','connConnecting','connHint'],HDR_APP)
