# Saves a self-contained copy of the .blend file and describes it.
# The user's own file is never written.
import json, os, sys, traceback
import bpy


def main():
    bpy.ops.wm.open_mainfile(filepath=os.environ["GPUDDLE_BLEND"], load_ui=False, use_scripts=False)
    warnings = []
    try:
        bpy.ops.file.pack_libraries()
    except RuntimeError as e:
        warnings.append(str(e).strip())
    try:
        bpy.ops.file.pack_all()
    except RuntimeError as e:
        warnings.append(str(e).strip())

    scene = bpy.context.scene
    r = scene.render
    if r.is_movie_format:
        # A movie cannot be split into frames; the sender can join them later.
        if hasattr(r.image_settings, "media_type"):
            r.image_settings.media_type = "IMAGE"
        r.image_settings.file_format = "PNG"
    r.use_overwrite = True
    r.use_placeholder = False

    info = {
        "start": scene.frame_start,
        "end": scene.frame_end,
        "step": scene.frame_step,
        "fps": r.fps / r.fps_base,
        "engine": r.engine,
        "external": sorted(set(bpy.utils.blend_paths(absolute=True, packed=False, local=False))),
        "warnings": warnings,
    }
    bpy.ops.wm.save_as_mainfile(filepath=os.environ["GPUDDLE_PACKED"], copy=True, compress=True)
    with open(os.environ["GPUDDLE_INFO"], "w", encoding="utf-8") as f:
        json.dump(info, f)


code = 1
try:
    main()
    code = 0
except BaseException:
    traceback.print_exc()
# A normal exit can hang in the bpy module after an error.
sys.stdout.flush()
sys.stderr.flush()
os._exit(code)
